package storage

import (
	"database/sql"
	"errors"

	"github.com/joerude/sudoku-bot-telegram/internal/domain"
)

// ErrGameNotCompleted is returned by ReopenGame when the game is not a live
// completed one (already reopened, or soft-deleted), so nothing was changed.
var ErrGameNotCompleted = errors.New("game is not completed")

// ErrGameNotPending is returned by FinalizeGame when the game is already
// completed (or soft-deleted): someone else closed it first, nothing was changed.
var ErrGameNotPending = errors.New("game is not pending")

// Game is one recorded (or in-progress) sudoku round.
type Game struct {
	ID         int64
	ChatID     int64
	SeasonID   int64
	Status     string
	Difficulty sql.NullString
	Mode       sql.NullString
	UsdokuCode sql.NullString
	CreatedBy  sql.NullInt64 // tg id of who started the game
	CreatedAt  string        // UTC datetime "2006-01-02 15:04:05"
	// CompletedAt is when the game was recorded (UTC, as CreatedAt); NULL while pending.
	CompletedAt sql.NullString
	Deleted     bool
	// The game's single chat card: its message id, the base text the live
	// updates append to, and the card kind ("invite" adds the RSVP button).
	PostMsgID sql.NullInt64
	PostText  sql.NullString
	PostKind  sql.NullString
	// A later time a player promised to come to a room nobody joined (UTC),
	// and who promised it (player id).
	MeetAt sql.NullString
	MeetBy sql.NullInt64
}

// gameCols is the column list every Game scan shares (see scanGame).
const gameCols = `id, chat_id, season_id, status, difficulty, mode, usdoku_code, created_by,
	created_at, completed_at, deleted, post_msg_id, post_text, post_kind, meet_at, meet_by`

func scanGame(row interface{ Scan(...any) error }) (*Game, error) {
	var g Game
	var deleted int
	err := row.Scan(&g.ID, &g.ChatID, &g.SeasonID, &g.Status, &g.Difficulty, &g.Mode,
		&g.UsdokuCode, &g.CreatedBy, &g.CreatedAt, &g.CompletedAt, &deleted, &g.PostMsgID, &g.PostText, &g.PostKind,
		&g.MeetAt, &g.MeetBy)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	g.Deleted = deleted != 0
	return &g, nil
}

// CreatePendingGame opens a new pending game for the chat's active season.
func (s *Store) CreatePendingGame(chatID, seasonID, createdBy int64, difficulty, mode string) (int64, error) {
	res, err := s.db.Exec(
		`INSERT INTO games(chat_id, season_id, status, difficulty, mode, created_by)
		 VALUES(?,?, 'pending', ?, ?, ?)`,
		chatID, seasonID, nullStr(difficulty), nullStr(mode), createdBy)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ActivePendingGame returns the chat's latest pending game, or nil.
func (s *Store) ActivePendingGame(chatID int64) (*Game, error) {
	return scanGame(s.db.QueryRow(
		`SELECT `+gameCols+` FROM games WHERE chat_id=? AND status='pending' AND deleted=0
		 ORDER BY id DESC LIMIT 1`, chatID))
}

// GameByID fetches a single game.
func (s *Store) GameByID(id int64) (*Game, error) {
	return scanGame(s.db.QueryRow(`SELECT `+gameCols+` FROM games WHERE id=?`, id))
}

// SetPostMsg remembers which chat message is the game's card.
func (s *Store) SetPostMsg(gameID, msgID int64) error {
	_, err := s.db.Exec(`UPDATE games SET post_msg_id=? WHERE id=?`, msgID, gameID)
	return err
}

// SetPostCard stores the card's message id together with its base text and kind,
// so live edits can be rebuilt after a restart.
func (s *Store) SetPostCard(gameID, msgID int64, text, kind string) error {
	_, err := s.db.Exec(
		`UPDATE games SET post_msg_id=?, post_text=?, post_kind=? WHERE id=?`,
		msgID, nullStr(text), nullStr(kind), gameID)
	return err
}

// SetPostText replaces the card's stored base text (e.g. after an RSVP refresh).
func (s *Store) SetPostText(gameID int64, text string) error {
	_, err := s.db.Exec(`UPDATE games SET post_text=? WHERE id=?`, nullStr(text), gameID)
	return err
}

// WatchableGame is a pending game that has a usdoku code to poll for results.
type WatchableGame struct {
	ID     int64
	ChatID int64
	Code   string
}

// PendingGamesWithCode lists pending games that carry a usdoku code, so polling
// can be resumed after a restart.
func (s *Store) PendingGamesWithCode() ([]WatchableGame, error) {
	rows, err := s.db.Query(
		`SELECT id, chat_id, usdoku_code FROM games
		 WHERE status='pending' AND deleted=0
		   AND usdoku_code IS NOT NULL AND usdoku_code <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WatchableGame
	for rows.Next() {
		var g WatchableGame
		if err := rows.Scan(&g.ID, &g.ChatID, &g.Code); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// PickedPlayerIDs returns player ids already recorded for a game, in finish order.
func (s *Store) PickedPlayerIDs(gameID int64) ([]int64, error) {
	rows, err := s.db.Query(
		`SELECT player_id FROM game_results WHERE game_id=? ORDER BY rank`, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// HasResults reports whether the game has any recorded result row, finisher or
// DNF: a manual recording is under way (or auto-record already wrote its rows).
func (s *Store) HasResults(gameID int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM game_results WHERE game_id=?`, gameID).Scan(&n)
	return n > 0, err
}

// AddPick appends a player to a game's finish order at the next rank.
func (s *Store) AddPick(gameID, playerID int64) error {
	return s.addPick(gameID, playerID, 0)
}

// AddPickTimed is AddPick with a known solve time in seconds; 0 stores NULL.
func (s *Store) AddPickTimed(gameID, playerID, durationSecs int64) error {
	return s.addPick(gameID, playerID, durationSecs)
}

// addPick takes the next rank and inserts in one statement, so two concurrent
// taps cannot both read the same MAX(rank). It only inserts into a live pending
// game (not completed, not soft-deleted); otherwise it is a no-op.
func (s *Store) addPick(gameID, playerID, durationSecs int64) error {
	var dur any
	if durationSecs > 0 {
		dur = durationSecs
	}
	_, err := s.db.Exec(
		`INSERT OR IGNORE INTO game_results(game_id, player_id, rank, duration_secs)
		 SELECT g.id, ?,
		        COALESCE((SELECT MAX(rank) FROM game_results WHERE game_id=g.id), 0)+1, ?
		 FROM games g WHERE g.id=? AND g.status='pending' AND g.deleted=0`,
		playerID, dur, gameID)
	return err
}

// RemoveLastPick deletes the most recently added finisher (highest rank). It
// only touches a pending game, so a stale picker cannot edit a closed one.
func (s *Store) RemoveLastPick(gameID int64) error {
	_, err := s.db.Exec(
		`DELETE FROM game_results WHERE game_id=?
		   AND rank=(SELECT MAX(rank) FROM game_results WHERE game_id=?)
		   AND game_id IN (SELECT id FROM games WHERE id=? AND status='pending')`,
		gameID, gameID, gameID)
	return err
}

// Pick is one finisher for ReplacePicks; DurationSecs 0 stores NULL.
type Pick struct {
	PlayerID     int64
	DurationSecs int64
}

// ReplacePicks rewrites a pending game's finish order to picks (ranks 1..n) in
// one transaction, so a concurrent tap never sees half of it. A completed or
// deleted game is left alone.
func (s *Store) ReplacePicks(gameID int64, picks []Pick) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM games WHERE id=? AND status='pending' AND deleted=0`,
		gameID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	if _, err := tx.Exec(`DELETE FROM game_results WHERE game_id=?`, gameID); err != nil {
		return err
	}
	for i, p := range picks {
		var dur any
		if p.DurationSecs > 0 {
			dur = p.DurationSecs
		}
		if _, err := tx.Exec(
			`INSERT INTO game_results(game_id, player_id, rank, duration_secs) VALUES(?, ?, ?, ?)`,
			gameID, p.PlayerID, i+1, dur); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ClearResults removes all picks of a pending game (used by reset / cancel).
// A completed game is left alone: use ReopenGame to edit it.
func (s *Store) ClearResults(gameID int64) error {
	_, err := s.db.Exec(
		`DELETE FROM game_results WHERE game_id=?
		   AND game_id IN (SELECT id FROM games WHERE id=? AND status='pending')`,
		gameID, gameID)
	return err
}

// FinalizeGame assigns points by rank from the table and marks the game
// completed. A duel closed this way counts as accepted (accepted_at is stamped
// when missing), so reopening it never turns it back into an open challenge the
// expiry ticker would burn. The status flip comes first and is conditional on
// 'pending', so of two concurrent finalizes (double tap, or manual vs
// auto-record) exactly one wins; the other gets ErrGameNotPending and changes
// nothing.
func (s *Store) FinalizeGame(gameID int64, table []int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.Exec(
		`UPDATE games SET status='completed', completed_at=datetime('now'),
		        accepted_at=CASE WHEN duel_target_id IS NOT NULL
		                         THEN COALESCE(accepted_at, datetime('now')) ELSE accepted_at END
		 WHERE id=? AND status='pending' AND deleted=0`, gameID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrGameNotPending
	}

	if err := scoreRows(tx, gameID, table); err != nil {
		return err
	}
	return tx.Commit()
}

// scoreRows sets every result row of the game to the points of its rank.
func scoreRows(tx *sql.Tx, gameID int64, table []int) error {
	rows, err := tx.Query(`SELECT id, rank FROM game_results WHERE game_id=?`, gameID)
	if err != nil {
		return err
	}
	type rr struct{ id, rank int64 }
	var all []rr
	for rows.Next() {
		var r rr
		if err := rows.Scan(&r.id, &r.rank); err != nil {
			rows.Close()
			return err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range all {
		pts := domain.PointsForRank(table, int(r.rank))
		if _, err := tx.Exec(`UPDATE game_results SET points=? WHERE id=?`, pts, r.id); err != nil {
			return err
		}
	}
	return nil
}

// CreditLateFinish turns a recorded non-finisher (rank 0) of a completed
// season game into the next finisher, with the solve time, and re-scores the
// game. The game keeps its completed_at, so its place in history and the
// events of the record stay put. False (nothing changed) when the game is not
// a completed, live season game or the player is not its non-finisher.
func (s *Store) CreditLateFinish(gameID, playerID, durationSecs int64, table []int) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var dur any
	if durationSecs > 0 {
		dur = durationSecs
	}
	res, err := tx.Exec(
		`UPDATE game_results
		    SET rank=(SELECT MAX(rank) FROM game_results WHERE game_id=?)+1, duration_secs=?
		  WHERE game_id=? AND player_id=? AND rank=0
		    AND game_id IN (SELECT id FROM games WHERE id=? AND status='completed'
		                      AND deleted=0 AND duel_target_id IS NULL)`,
		gameID, dur, gameID, playerID, gameID)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if err := scoreRows(tx, gameID, table); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// ReopenGame moves a completed game back to pending and clears its picks. The
// game is marked reminded: the creator is editing it right now, so the stale
// nudge must not rewrite the picker they are using. Returns
// ErrGameNotCompleted (changing nothing) if the game is not completed or is
// soft-deleted, so a repeated or stale "edit" cannot wipe a game that is
// already being re-recorded.
func (s *Store) ReopenGame(gameID int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(
		`UPDATE games SET status='pending', completed_at=NULL, reminded=1
		 WHERE id=? AND status='completed' AND deleted=0`, gameID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrGameNotCompleted
	}
	if _, err := tx.Exec(`DELETE FROM game_results WHERE game_id=?`, gameID); err != nil {
		return err
	}
	return tx.Commit()
}

// SoftDeleteGame marks a game as deleted so it stops counting toward standings,
// but keeps the row and its results so it can be restored.
func (s *Store) SoftDeleteGame(gameID int64) error {
	if _, err := s.db.Exec(`UPDATE games SET deleted=1 WHERE id=?`, gameID); err != nil {
		return err
	}
	s.settleSeriesOf(gameID)
	return nil
}

// RestoreGame un-deletes a previously soft-deleted game; a game that is not
// deleted is left alone (restored=false), so a second tap changes nothing. A
// pending game is not brought back while the chat has another live pending game
// (the league holds one at a time): restored=false then, and nothing changes.
// Checked in the same statement, so two restores cannot both win.
func (s *Store) RestoreGame(gameID int64) (restored bool, err error) {
	defer func() {
		if restored {
			s.settleSeriesOf(gameID)
		}
	}()
	return s.execOne(
		`UPDATE games SET deleted=0
		 WHERE id=? AND deleted=1 AND (status<>'pending' OR NOT EXISTS (
		     SELECT 1 FROM games o
		     WHERE o.chat_id=games.chat_id AND o.status='pending' AND o.deleted=0 AND o.id<>games.id))`,
		gameID)
}

// ResultRow is one finisher of a game, joined with the player name.
type ResultRow struct {
	PlayerID int64
	Name     string
	Rank     int
	Points   int
	Duration int // solve time in seconds; 0 = unknown (manual entry)
}

// AddDNF records a player who joined but did not finish: rank 0 (scores 0,
// marks a non-finisher) with no solve time. Safe to call after finishers; a
// no-op unless the game is a live pending one.
func (s *Store) AddDNF(gameID, playerID int64) error {
	_, err := s.db.Exec(
		`INSERT OR IGNORE INTO game_results(game_id, player_id, rank, duration_secs)
		 SELECT g.id, ?, 0, NULL FROM games g
		 WHERE g.id=? AND g.status='pending' AND g.deleted=0`,
		playerID, gameID)
	return err
}

// GameResults returns a game's finishers in rank order with names and points.
// DNF rows (rank 0) sort after all finishers.
func (s *Store) GameResults(gameID int64) ([]ResultRow, error) {
	rows, err := s.db.Query(`
		SELECT gr.player_id, p.name, gr.rank, gr.points, gr.duration_secs
		FROM game_results gr
		JOIN players p ON p.id = gr.player_id
		WHERE gr.game_id=? ORDER BY (gr.rank=0), gr.rank`, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ResultRow
	for rows.Next() {
		var (
			r   ResultRow
			dur sql.NullInt64
		)
		if err := rows.Scan(&r.PlayerID, &r.Name, &r.Rank, &r.Points, &dur); err != nil {
			return nil, err
		}
		if dur.Valid {
			r.Duration = int(dur.Int64)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetPickDuration fills a finisher's solve time (seconds) if not already set.
func (s *Store) SetPickDuration(gameID, playerID, durationSecs int64) error {
	_, err := s.db.Exec(
		`UPDATE game_results SET duration_secs=?
		 WHERE game_id=? AND player_id=? AND duration_secs IS NULL`,
		durationSecs, gameID, playerID)
	return err
}

// SetUsdokuCode attaches an optional usdoku game code to a game.
func (s *Store) SetUsdokuCode(gameID int64, code string) error {
	_, err := s.db.Exec(`UPDATE games SET usdoku_code=? WHERE id=?`, code, gameID)
	return err
}

// SetPuzzle stores a game's starting grid once; a later call never rewrites it.
func (s *Store) SetPuzzle(gameID int64, puzzle string) error {
	_, err := s.db.Exec(`UPDATE games SET puzzle=? WHERE id=? AND (puzzle IS NULL OR puzzle='')`, puzzle, gameID)
	return err
}

// BoardGame finds the chat's latest live game with a stored starting grid; code
// (case-insensitive) narrows it to that usdoku room, "" takes any. nil = none.
// Latest first, because usdoku hands the same short codes out again over time.
func (s *Store) BoardGame(chatID int64, code string) (*Game, error) {
	return scanGame(s.db.QueryRow(
		`SELECT `+gameCols+` FROM games
		 WHERE chat_id=? AND deleted=0 AND puzzle IS NOT NULL AND puzzle<>''
		   AND (?='' OR UPPER(usdoku_code)=UPPER(?))
		 ORDER BY id DESC LIMIT 1`, chatID, code, code))
}

// SeasonBoard is one counted season game's stored starting grid, with its room
// code and winner (both "" when unknown).
type SeasonBoard struct {
	GameID int64
	Code   string
	Puzzle string
	Winner string
}

// BoardsSince returns the stored starting grids of the season games completed
// since sinceUTC, oldest first. Games without a grid (recorded by hand, or
// played before grids were kept) are left out.
func (s *Store) BoardsSince(chatID, seasonID int64, sinceUTC string) ([]SeasonBoard, error) {
	rows, err := s.db.Query(`
		SELECT g.id, COALESCE(g.usdoku_code, ''), g.puzzle,
		       COALESCE((SELECT p.name FROM game_results gr JOIN players p ON p.id = gr.player_id
		                 WHERE gr.game_id = g.id AND gr.rank = 1 LIMIT 1), '')
		FROM games g
		WHERE g.chat_id = ? AND g.season_id = ? AND `+sqlSeasonalGames+`
		  AND g.completed_at >= ? AND g.puzzle IS NOT NULL AND g.puzzle <> ''
		ORDER BY g.completed_at, g.id`, chatID, seasonID, sinceUTC)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SeasonBoard
	for rows.Next() {
		var b SeasonBoard
		if err := rows.Scan(&b.GameID, &b.Code, &b.Puzzle, &b.Winner); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// PuzzlesBetween returns stored starting grids (game_id -> 81-char puzzle) for
// all completed non-deleted games in [fromUTC, toUTC), including duels.
func (s *Store) PuzzlesBetween(chatID int64, fromUTC, toUTC string) (map[int64]string, error) {
	rows, err := s.db.Query(`
		SELECT g.id, g.puzzle FROM games g
		WHERE g.chat_id = ? AND `+sqlCompletedGames+`
		  AND g.completed_at >= ? AND g.completed_at < ?
		  AND g.puzzle IS NOT NULL AND g.puzzle <> ''`, chatID, fromUTC, toUTC)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var p string
		if err := rows.Scan(&id, &p); err != nil {
			return nil, err
		}
		out[id] = p
	}
	return out, rows.Err()
}

// Puzzle returns a game's stored starting grid, "" when there is none.
func (s *Store) Puzzle(gameID int64) (string, error) {
	var p sql.NullString
	err := s.db.QueryRow(`SELECT puzzle FROM games WHERE id=?`, gameID).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return p.String, err
}

// AttachUsdokuCode binds a usdoku room to a live pending game that has none yet.
// False means nothing changed: the game already has a room, or is closed or
// deleted. Conditional so two /code calls cannot start two watchers.
func (s *Store) AttachUsdokuCode(gameID int64, code string) (bool, error) {
	res, err := s.db.Exec(
		`UPDATE games SET usdoku_code=?
		 WHERE id=? AND status='pending' AND deleted=0
		   AND (usdoku_code IS NULL OR usdoku_code='')`, code, gameID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SetGameParams overwrites a game's difficulty and mode; an empty value keeps
// the current one. Used to align a game with the room it was bound to.
func (s *Store) SetGameParams(gameID int64, difficulty, mode string) error {
	_, err := s.db.Exec(
		`UPDATE games SET difficulty=COALESCE(NULLIF(?, ''), difficulty),
		                  mode=COALESCE(NULLIF(?, ''), mode)
		 WHERE id=?`, difficulty, mode, gameID)
	return err
}

// SetDuelTarget records which player a duel game challenges (NULL = open invite).
func (s *Store) SetDuelTarget(gameID, targetPlayerID int64) error {
	_, err := s.db.Exec(`UPDATE games SET duel_target_id=? WHERE id=?`, targetPlayerID, gameID)
	return err
}

// DuelPlayerIDs resolves a duel's two participants: the creator (created_by
// tg id → player) first, then the challenge target. Returns nil when the game
// is not a duel, or when the creator can't be mapped to a player (old rows) —
// callers then treat the game as open to everyone.
func (s *Store) DuelPlayerIDs(gameID int64) ([]int64, error) {
	var target, creator sql.NullInt64
	err := s.db.QueryRow(`
		SELECT g.duel_target_id,
		       (SELECT p.id FROM players p WHERE p.chat_id=g.chat_id AND p.tg_id=g.created_by)
		FROM games g WHERE g.id=?`, gameID).Scan(&target, &creator)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !target.Valid || !creator.Valid || target.Int64 == creator.Int64 {
		return nil, nil
	}
	return []int64{creator.Int64, target.Int64}, nil
}

// DuelTargetID returns the challenged player id and true, or (0, false) when the
// game is not a duel.
func (s *Store) DuelTargetID(gameID int64) (int64, bool, error) {
	var t sql.NullInt64
	err := s.db.QueryRow(`SELECT duel_target_id FROM games WHERE id=?`, gameID).Scan(&t)
	if err == sql.ErrNoRows {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if !t.Valid {
		return 0, false, nil
	}
	return t.Int64, true, nil
}

// ToggleRsvp flips a player's "in" state for a game; returns whether they are now in.
func (s *Store) ToggleRsvp(gameID, playerID int64) (bool, error) {
	var exists int
	if err := s.db.QueryRow(
		`SELECT 1 FROM game_rsvp WHERE game_id=? AND player_id=?`, gameID, playerID).
		Scan(&exists); err == nil {
		_, err := s.db.Exec(`DELETE FROM game_rsvp WHERE game_id=? AND player_id=?`, gameID, playerID)
		return false, err
	} else if err != sql.ErrNoRows {
		return false, err
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO game_rsvp(game_id, player_id) VALUES(?,?)`, gameID, playerID)
	return true, err
}

// RsvpPlayers returns the active players who said they're in, ordered by name.
func (s *Store) RsvpPlayers(gameID int64) ([]Player, error) {
	rows, err := s.db.Query(
		`SELECT p.id, p.chat_id, p.tg_id, p.name, p.username, p.usdoku_nick
		 FROM game_rsvp r JOIN players p ON p.id = r.player_id
		 WHERE r.game_id=? AND p.active=1 ORDER BY p.name COLLATE NOCASE`, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Player
	for rows.Next() {
		var p Player
		if err := rows.Scan(&p.ID, &p.ChatID, &p.TgID, &p.Name, &p.Username, &p.UsdokuNick); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func nullStr(v string) sql.NullString {
	if v == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: v, Valid: true}
}
