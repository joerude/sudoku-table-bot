package storage

import (
	"database/sql"
	"encoding/json"
	"strconv"
)

// Tournament is a multi-board evening session (Grand Prix or Escalation Ladder).
// Each board is a normal seasonal game with games.tourney_id pointing here.
type Tournament struct {
	ID       int64
	ChatID   int64
	Kind     string   // gp3 | ladder | ladder_hard
	Rounds   []string // difficulty per board, e.g. ["easy","medium","hard"]
	Status   string   // active | done | cancelled
	WinnerID sql.NullInt64
}

// TourneyStanding is one player's cumulative score inside a tournament.
type TourneyStanding struct {
	PlayerID int64
	Name     string
	Points   int
	Wins     int
	Games    int
}

const tourneyCols = `id, chat_id, kind, rounds_json, status, winner_id`

func scanTourney(row interface{ Scan(...any) error }) (*Tournament, error) {
	var t Tournament
	var rj string
	err := row.Scan(&t.ID, &t.ChatID, &t.Kind, &rj, &t.Status, &t.WinnerID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(rj), &t.Rounds)
	return &t, nil
}

// CreateTournament opens a new evening tournament for a chat.
func (s *Store) CreateTournament(chatID int64, kind string, rounds []string) (int64, error) {
	rj, _ := json.Marshal(rounds)
	res, err := s.db.Exec(
		`INSERT INTO tournaments(chat_id, kind, rounds_json) VALUES(?,?,?)`,
		chatID, kind, string(rj))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ActiveTournament returns the chat's active tournament, nil if none.
func (s *Store) ActiveTournament(chatID int64) (*Tournament, error) {
	return scanTourney(s.db.QueryRow(`SELECT `+tourneyCols+` FROM tournaments
		WHERE chat_id=? AND status='active' ORDER BY id DESC LIMIT 1`, chatID))
}

// TournamentByID fetches a tournament by id.
func (s *Store) TournamentByID(id int64) (*Tournament, error) {
	return scanTourney(s.db.QueryRow(`SELECT `+tourneyCols+` FROM tournaments WHERE id=?`, id))
}

// SetGameTourney attaches a seasonal game to a tournament.
func (s *Store) SetGameTourney(gameID, tourneyID int64) error {
	_, err := s.db.Exec(`UPDATE games SET tourney_id=? WHERE id=?`, tourneyID, gameID)
	return err
}

// TournamentOfGame returns the tournament a game belongs to, nil if none.
func (s *Store) TournamentOfGame(gameID int64) (*Tournament, error) {
	return scanTourney(s.db.QueryRow(`SELECT `+tourneyCols+` FROM tournaments
		WHERE id=(SELECT tourney_id FROM games WHERE id=?)`, gameID))
}

// TournamentCompletedCount returns how many non-deleted boards of the tournament are completed.
func (s *Store) TournamentCompletedCount(tourneyID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM games WHERE tourney_id=? AND status='completed' AND deleted=0`, tourneyID).Scan(&n)
	return n, err
}

// TournamentBoardNumber returns the 1-based ordinal of gameID among completed boards of tourneyID.
func (s *Store) TournamentBoardNumber(tourneyID, gameID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM games WHERE tourney_id=? AND status='completed' AND deleted=0 AND id<=?`,
		tourneyID, gameID).Scan(&n)
	return n, err
}

// TournamentStandings computes cumulative tournament points, wins, and boards played
// across completed boards up to upToGameID (0 = all completed boards).
func (s *Store) TournamentStandings(tourneyID, upToGameID int64) ([]TourneyStanding, error) {
	query := `
		SELECT p.id, p.name, COALESCE(SUM(gr.points), 0) AS pts,
		       SUM(CASE WHEN gr.rank = 1 THEN 1 ELSE 0 END) AS wins,
		       COUNT(gr.id) AS games
		FROM game_results gr
		JOIN games g ON g.id = gr.game_id
		JOIN players p ON p.id = gr.player_id
		WHERE g.tourney_id=? AND g.status='completed' AND g.deleted=0`
	args := []any{tourneyID}
	if upToGameID > 0 {
		query += ` AND g.id <= ?`
		args = append(args, upToGameID)
	}
	query += ` GROUP BY p.id ORDER BY pts DESC, wins DESC, p.id ASC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TourneyStanding
	for rows.Next() {
		var r TourneyStanding
		if err := rows.Scan(&r.PlayerID, &r.Name, &r.Points, &r.Wins, &r.Games); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SettleTournament recomputes status/winner once all rounds are completed.
func (s *Store) SettleTournament(tourneyID int64) (*Tournament, int, []TourneyStanding, error) {
	t, err := s.TournamentByID(tourneyID)
	if err != nil || t == nil {
		return t, 0, nil, err
	}
	done, err := s.TournamentCompletedCount(tourneyID)
	if err != nil {
		return t, 0, nil, err
	}
	standings, err := s.TournamentStandings(tourneyID, 0)
	if err != nil {
		return t, done, nil, err
	}
	if t.Status != "active" && t.Status != "done" {
		return t, done, standings, nil
	}
	status := "active"
	var winner sql.NullInt64
	if done >= len(t.Rounds) && len(t.Rounds) > 0 {
		status = "done"
		if len(standings) > 0 && standings[0].Points > 0 {
			winner = sql.NullInt64{Int64: standings[0].PlayerID, Valid: true}
		}
	}
	if status != t.Status || winner != t.WinnerID {
		if _, err := s.db.Exec(`UPDATE tournaments SET status=?, winner_id=? WHERE id=? AND status IN ('active','done')`,
			status, winner, tourneyID); err != nil {
			return t, done, standings, err
		}
		t.Status, t.WinnerID = status, winner
	}
	return t, done, standings, nil
}

// CloseTournament marks an active tournament cancelled/done.
func (s *Store) CloseTournament(tourneyID int64, status string) (bool, error) {
	res, err := s.db.Exec(`UPDATE tournaments SET status=? WHERE id=? AND status='active'`, status, tourneyID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// AbandonStaleTournaments closes active tournaments with no pending board and idle for idleMinutes.
func (s *Store) AbandonStaleTournaments(idleMinutes int) ([]Tournament, error) {
	cutoff := "-" + strconv.Itoa(idleMinutes) + " minutes"
	rows, err := s.db.Query(`
		SELECT `+tourneyCols+` FROM tournaments t
		WHERE t.status='active'
		  AND NOT EXISTS (SELECT 1 FROM games g WHERE g.tourney_id=t.id AND g.status='pending' AND g.deleted=0)
		  AND COALESCE((SELECT MAX(g.completed_at) FROM games g WHERE g.tourney_id=t.id AND g.deleted=0), t.created_at) < datetime('now', ?)`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Tournament
	for rows.Next() {
		var t Tournament
		var rj string
		if err := rows.Scan(&t.ID, &t.ChatID, &t.Kind, &rj, &t.Status, &t.WinnerID); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(rj), &t.Rounds)
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var closed []Tournament
	for _, t := range out {
		if ok, err := s.CloseTournament(t.ID, "done"); err == nil && ok {
			t.Status = "done"
			closed = append(closed, t)
		}
	}
	return closed, nil
}
