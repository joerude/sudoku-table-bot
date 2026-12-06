package storage

import (
	"database/sql"
	"encoding/json"
	"strconv"
)

// KothSession is an active or completed King of the Hill 1v1 rotation.
type KothSession struct {
	ID         int64
	ChatID     int64
	Difficulty string
	KingID     int64
	Queue      []int64 // challenger IDs in turn order; Queue[0] is next up
	Defenses   int     // current king's consecutive defenses
	BestKingID int64
	BestReign  int
	Status     string // active | done
}

// KothGame is one non-deleted duel bout belonging to a KothSession.
type KothGame struct {
	GameID   int64
	Status   string
	WinnerID int64
	LoserID  int64
}

const kothCols = `id, chat_id, difficulty, king_id, queue_json, defenses, COALESCE(best_king_id, 0), best_reign, status`

func scanKoth(row interface{ Scan(...any) error }) (*KothSession, error) {
	var k KothSession
	var qj string
	err := row.Scan(&k.ID, &k.ChatID, &k.Difficulty, &k.KingID, &qj, &k.Defenses, &k.BestKingID, &k.BestReign, &k.Status)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(qj), &k.Queue)
	return &k, nil
}

// CreateKoth starts a new active King of the Hill session.
func (s *Store) CreateKoth(chatID int64, difficulty string, kingID int64, queue []int64) (int64, error) {
	qj, _ := json.Marshal(queue)
	res, err := s.db.Exec(
		`INSERT INTO koth_sessions(chat_id, difficulty, king_id, queue_json, best_king_id, best_reign)
		 VALUES(?,?,?,?,?,0)`, chatID, difficulty, kingID, string(qj), kingID)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ActiveKoth returns the chat's active King of the Hill session, nil if none.
func (s *Store) ActiveKoth(chatID int64) (*KothSession, error) {
	return scanKoth(s.db.QueryRow(`SELECT `+kothCols+` FROM koth_sessions
		WHERE chat_id=? AND status='active' ORDER BY id DESC LIMIT 1`, chatID))
}

// KothByID fetches a King of the Hill session by id.
func (s *Store) KothByID(id int64) (*KothSession, error) {
	return scanKoth(s.db.QueryRow(`SELECT `+kothCols+` FROM koth_sessions WHERE id=?`, id))
}

// SetGameKoth links a duel game to a King of the Hill session.
func (s *Store) SetGameKoth(gameID, kothID int64) error {
	_, err := s.db.Exec(`UPDATE games SET koth_id=? WHERE id=?`, kothID, gameID)
	return err
}

// KothOfGame returns the King of the Hill session a game belongs to, nil if none.
func (s *Store) KothOfGame(gameID int64) (*KothSession, error) {
	return scanKoth(s.db.QueryRow(`SELECT `+kothCols+` FROM koth_sessions
		WHERE id=(SELECT koth_id FROM games WHERE id=?)`, gameID))
}

// KothGames lists a session's non-deleted bouts in play order.
func (s *Store) KothGames(kothID int64) ([]KothGame, error) {
	rows, err := s.db.Query(`
		SELECT g.id, g.status,
		       COALESCE((SELECT gr.player_id FROM game_results gr WHERE gr.game_id=g.id AND gr.rank=1 AND g.status='completed'), 0),
		       COALESCE((SELECT gr.player_id FROM game_results gr WHERE gr.game_id=g.id AND gr.rank<>1 AND g.status='completed' LIMIT 1), 0)
		FROM games g
		WHERE g.koth_id=? AND g.deleted=0
		ORDER BY g.id`, kothID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KothGame
	for rows.Next() {
		var g KothGame
		if err := rows.Scan(&g.GameID, &g.Status, &g.WinnerID, &g.LoserID); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// AdvanceKoth updates king, challenger queue, defense streak, and best reign after a bout.
func (s *Store) AdvanceKoth(kothID, winnerID, loserID int64) (*KothSession, error) {
	k, err := s.KothByID(kothID)
	if err != nil || k == nil || k.Status != "active" {
		return k, err
	}
	if winnerID == 0 || loserID == 0 {
		return k, nil
	}
	if winnerID == k.KingID {
		k.Defenses++
	} else {
		k.KingID = winnerID
		k.Defenses = 1
	}
	if k.Defenses > k.BestReign {
		k.BestReign = k.Defenses
		k.BestKingID = k.KingID
	}
	// Rebuild queue: keep waiting challengers (excluding winner & loser), append loser to the back.
	nextQ := make([]int64, 0, len(k.Queue))
	for _, id := range k.Queue {
		if id != winnerID && id != loserID {
			nextQ = append(nextQ, id)
		}
	}
	nextQ = append(nextQ, loserID)
	k.Queue = nextQ
	qj, _ := json.Marshal(k.Queue)
	_, err = s.db.Exec(
		`UPDATE koth_sessions SET king_id=?, queue_json=?, defenses=?, best_king_id=?, best_reign=?, updated_at=datetime('now')
		 WHERE id=?`, k.KingID, string(qj), k.Defenses, k.BestKingID, k.BestReign, kothID)
	return k, err
}

// CloseKoth marks an active King of the Hill session done; false if already closed.
func (s *Store) CloseKoth(kothID int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE koth_sessions SET status='done', updated_at=datetime('now') WHERE id=? AND status='active'`, kothID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// AbandonStaleKoth closes active sessions with no pending bout and no activity for idleMinutes.
func (s *Store) AbandonStaleKoth(idleMinutes int) ([]KothSession, error) {
	cutoff := "-" + strconv.Itoa(idleMinutes) + " minutes"
	rows, err := s.db.Query(`
		SELECT `+kothCols+` FROM koth_sessions k
		WHERE k.status='active'
		  AND NOT EXISTS (SELECT 1 FROM games g WHERE g.koth_id=k.id AND g.status='pending' AND g.deleted=0)
		  AND k.updated_at < datetime('now', ?)`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KothSession
	for rows.Next() {
		var k KothSession
		var qj string
		if err := rows.Scan(&k.ID, &k.ChatID, &k.Difficulty, &k.KingID, &qj, &k.Defenses, &k.BestKingID, &k.BestReign, &k.Status); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(qj), &k.Queue)
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var closed []KothSession
	for _, k := range out {
		if ok, err := s.CloseKoth(k.ID); err == nil && ok {
			k.Status = "done"
			closed = append(closed, k)
		}
	}
	return closed, nil
}
