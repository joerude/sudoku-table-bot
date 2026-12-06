package storage

import (
	"database/sql"

	"github.com/joerude/sudoku-bot-telegram/internal/domain"
)

// ChatSpeedRecord is the fastest timed solve in a chat at one difficulty.
type ChatSpeedRecord struct {
	PlayerID    int64
	PlayerName  string
	Duration    int
	CompletedAt string // UTC "2006-01-02 15:04:05"
}

// ChatBestSecsBefore returns the fastest timed solve in the chat at difficulty
// among completed games before excludeGameID (both seasonal games and duels).
// Ties break by earliest completion (the incumbent record holder).
func (s *Store) ChatBestSecsBefore(chatID int64, difficulty string, excludeGameID int64) (*ChatSpeedRecord, error) {
	var r ChatSpeedRecord
	err := s.db.QueryRow(`
		SELECT gr.player_id, p.name, gr.duration_secs, COALESCE(g.completed_at, '')
		FROM game_results gr
		JOIN games g ON g.id = gr.game_id
		JOIN players p ON p.id = gr.player_id
		WHERE g.chat_id = ? AND g.id < ? AND g.difficulty = ?
		  AND `+sqlCompletedGames+`
		  AND gr.rank >= 1 AND gr.duration_secs IS NOT NULL AND gr.duration_secs > 0
		ORDER BY gr.duration_secs ASC, g.id ASC
		LIMIT 1`, chatID, excludeGameID, difficulty).
		Scan(&r.PlayerID, &r.PlayerName, &r.Duration, &r.CompletedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// WeekdayWin is a completed seasonal game's winner and UTC completion time.
type WeekdayWin struct {
	PlayerID    int64
	PlayerName  string
	CompletedAt string // UTC "2006-01-02 15:04:05"
}

// CompletedSeasonalWinnersSince returns every completed seasonal game's winner
// (rank = 1) with its UTC completion timestamp since sinceUTC, newest first.
func (s *Store) CompletedSeasonalWinnersSince(chatID int64, sinceUTC string) ([]WeekdayWin, error) {
	rows, err := s.db.Query(`
		SELECT gr.player_id, p.name, COALESCE(g.completed_at, '')
		FROM game_results gr
		JOIN games g ON g.id = gr.game_id
		JOIN players p ON p.id = gr.player_id
		WHERE g.chat_id = ? AND p.active = 1 AND gr.rank = 1
		  AND `+sqlSeasonalGames+` AND g.completed_at >= ?
		ORDER BY g.id DESC`, chatID, sinceUTC)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WeekdayWin
	for rows.Next() {
		var w WeekdayWin
		if err := rows.Scan(&w.PlayerID, &w.PlayerName, &w.CompletedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// PairOutcome is one completed game shared by two players where one beat the
// other (a finisher beats a DNF; two DNFs are excluded).
type PairOutcome struct {
	GameID   int64
	WinnerID int64
	LoserID  int64
}

// PairHistory returns all decided completed games (seasonal + duels) shared by
// players aID and bID, newest first.
func (s *Store) PairHistory(chatID, aID, bID int64) ([]PairOutcome, error) {
	rows, err := s.db.Query(`
		SELECT g.id,
		       CASE WHEN a.rank > 0 AND (b.rank = 0 OR a.rank < b.rank) THEN a.player_id ELSE b.player_id END AS winner_id,
		       CASE WHEN a.rank > 0 AND (b.rank = 0 OR a.rank < b.rank) THEN b.player_id ELSE a.player_id END AS loser_id
		FROM game_results a
		JOIN game_results b ON b.game_id = a.game_id AND b.player_id = ?
		JOIN games g ON g.id = a.game_id
		WHERE a.player_id = ? AND g.chat_id = ? AND `+sqlCompletedGames+`
		  AND (a.rank > 0 OR b.rank > 0) AND a.rank <> b.rank
		ORDER BY g.id DESC`, bID, aID, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PairOutcome
	for rows.Next() {
		var o PairOutcome
		if err := rows.Scan(&o.GameID, &o.WinnerID, &o.LoserID); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// DifficultyLeader is one active player's career win record at a difficulty.
type DifficultyLeader struct {
	PlayerID int64
	Name     string
	Wins     int
	Games    int
	BestSecs int
}

// DifficultyLeaders returns per-player career seasonal stats at difficulty,
// ordered by win rate desc, wins desc, games desc.
func (s *Store) DifficultyLeaders(chatID int64, difficulty string) ([]DifficultyLeader, error) {
	rows, err := s.db.Query(`
		SELECT p.id, p.name,
		       COALESCE(SUM(CASE WHEN gr.rank = 1 THEN 1 ELSE 0 END), 0) AS wins,
		       COUNT(*) AS games,
		       COALESCE(MIN(CASE WHEN gr.duration_secs > 0 THEN gr.duration_secs END), 0) AS best_secs
		FROM players p
		JOIN game_results gr ON gr.player_id = p.id
		JOIN games g ON g.id = gr.game_id
		WHERE p.chat_id = ? AND p.active = 1
		  AND `+sqlSeasonalGames+` AND g.difficulty = ?
		GROUP BY p.id, p.name
		ORDER BY (CAST(wins AS REAL) / games) DESC, wins DESC, games DESC, p.name COLLATE NOCASE`,
		chatID, difficulty)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DifficultyLeader
	for rows.Next() {
		var d DifficultyLeader
		if err := rows.Scan(&d.PlayerID, &d.Name, &d.Wins, &d.Games, &d.BestSecs); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GamesForRatingBefore returns every completed, non-deleted game completed
// strictly before beforeUTC (UTC "2006-01-02 15:04:05"), ordered by game id.
func (s *Store) GamesForRatingBefore(chatID int64, beforeUTC string) ([]domain.RatingGame, error) {
	rows, err := s.db.Query(`
		SELECT g.id, gr.player_id, gr.rank
		FROM games g
		JOIN game_results gr ON gr.game_id = g.id
		WHERE g.chat_id = ? AND `+sqlCompletedGames+` AND g.completed_at < ?
		ORDER BY g.id, gr.rank`, chatID, beforeUTC)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.RatingGame
	idx := map[int64]int{}
	for rows.Next() {
		var gid, pid int64
		var rank int
		if err := rows.Scan(&gid, &pid, &rank); err != nil {
			return nil, err
		}
		i, ok := idx[gid]
		if !ok {
			out = append(out, domain.RatingGame{ID: gid})
			i = len(out) - 1
			idx[gid] = i
		}
		out[i].Participants = append(out[i].Participants,
			domain.RatingResult{PlayerID: pid, Rank: rank})
	}
	return out, rows.Err()
}

// SetGameCompletedAt overrides a completed game's completed_at timestamp (UTC
// "2006-01-02 15:04:05"); intended for tests seeding historical timelines.
func (s *Store) SetGameCompletedAt(gameID int64, utc string) error {
	_, err := s.db.Exec(`UPDATE games SET completed_at=? WHERE id=?`, utc, gameID)
	return err
}
