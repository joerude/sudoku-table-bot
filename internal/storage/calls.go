package storage

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// callTimeLayout is how game_calls stores times (UTC).
const callTimeLayout = "2006-01-02 15:04:05"

// ErrCallOpen means the chat already has an open call to play.
var ErrCallOpen = errors.New("a call is already open in this chat")

// Call is a call to play: a room is opened only after every member answered
// «Играю». Members are the active players at the moment of the call.
type Call struct {
	ID         int64
	ChatID     int64
	CreatedBy  int64 // player id
	Difficulty string
	Mode       string
	MsgID      int64 // 0 until the call message is sent
	// Status: open | started (a room was or is being made) | declined |
	// cancelled (the caller said no) | expired.
	Status    string
	GameID    int64 // 0 until the room exists
	ExpiresAt time.Time
}

// Expired reports whether the call's time is over at now.
func (c Call) Expired(now time.Time) bool { return !now.Before(c.ExpiresAt) }

// CallVote is one member's answer: "" (not yet), "yes" or "no".
type CallVote struct {
	Player Player
	Answer string
}

// CallReady reports whether every member said yes.
func CallReady(votes []CallVote) bool {
	if len(votes) == 0 {
		return false
	}
	for _, v := range votes {
		if v.Answer != "yes" {
			return false
		}
	}
	return true
}

// CallWaiting returns the members who have not said yes yet.
func CallWaiting(votes []CallVote) []Player {
	var out []Player
	for _, v := range votes {
		if v.Answer != "yes" {
			out = append(out, v.Player)
		}
	}
	return out
}

// CreateCall opens a call for members (the caller first, already «yes») and
// returns its id. ErrCallOpen when the chat has an open call.
func (s *Store) CreateCall(chatID, createdBy int64, difficulty, mode string, expiresAt time.Time, members []int64) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO game_calls(chat_id, created_by, difficulty, mode, expires_at)
		VALUES(?, ?, ?, ?, ?)`, chatID, createdBy, difficulty, mode, expiresAt.UTC().Format(callTimeLayout))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return 0, ErrCallOpen
		}
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`INSERT INTO game_call_votes(call_id, player_id, answer) VALUES(?, ?, 'yes')`,
		id, createdBy); err != nil {
		return 0, err
	}
	for _, pid := range members {
		if pid == createdBy {
			continue
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO game_call_votes(call_id, player_id) VALUES(?, ?)`,
			id, pid); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

const callCols = `id, chat_id, created_by, difficulty, mode, COALESCE(msg_id, 0), status,
	COALESCE(game_id, 0), expires_at`

func scanCall(row interface{ Scan(...any) error }) (*Call, error) {
	var c Call
	var exp string
	if err := row.Scan(&c.ID, &c.ChatID, &c.CreatedBy, &c.Difficulty, &c.Mode, &c.MsgID,
		&c.Status, &c.GameID, &exp); err != nil {
		return nil, err
	}
	t, err := time.ParseInLocation(callTimeLayout, exp, time.UTC)
	if err != nil {
		return nil, err
	}
	c.ExpiresAt = t
	return &c, nil
}

// CallByID returns a call, nil when there is none.
func (s *Store) CallByID(id int64) (*Call, error) {
	c, err := scanCall(s.db.QueryRow(`SELECT `+callCols+` FROM game_calls WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

// OpenCall returns the chat's open call, nil when there is none. It may be
// past its time if the ticker has not closed it yet.
func (s *Store) OpenCall(chatID int64) (*Call, error) {
	c, err := scanCall(s.db.QueryRow(
		`SELECT `+callCols+` FROM game_calls WHERE chat_id=? AND status='open'`, chatID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

// SetCallMsg stores the id of the call's message.
func (s *Store) SetCallMsg(id, msgID int64) error {
	_, err := s.db.Exec(`UPDATE game_calls SET msg_id=? WHERE id=?`, msgID, id)
	return err
}

// SetCallGame links the call to the game it opened.
func (s *Store) SetCallGame(id, gameID int64) error {
	_, err := s.db.Exec(`UPDATE game_calls SET game_id=? WHERE id=?`, gameID, id)
	return err
}

// CallVotes returns the members and their answers in call order (the caller
// first).
func (s *Store) CallVotes(id int64) ([]CallVote, error) {
	rows, err := s.db.Query(
		`SELECT p.id, p.chat_id, p.tg_id, p.name, p.username, p.usdoku_nick, v.answer
		 FROM game_call_votes v JOIN players p ON p.id = v.player_id
		 WHERE v.call_id=? ORDER BY v.rowid`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CallVote
	for rows.Next() {
		var v CallVote
		p := &v.Player
		if err := rows.Scan(&p.ID, &p.ChatID, &p.TgID, &p.Name, &p.Username, &p.UsdokuNick, &v.Answer); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// VoteCall stores a member's answer on an open call. member=false when the
// player is not in the call or the call is no longer open.
func (s *Store) VoteCall(id, playerID int64, answer string) (member bool, err error) {
	res, err := s.db.Exec(`UPDATE game_call_votes SET answer=?
		WHERE call_id=? AND player_id=?
		  AND call_id IN (SELECT id FROM game_calls WHERE status='open')`, answer, id, playerID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SetCallStatus moves a call from one status to another and reports whether
// this call made the move: of two simultaneous taps only one wins.
func (s *Store) SetCallStatus(id int64, from, to string) (bool, error) {
	res, err := s.db.Exec(`UPDATE game_calls SET status=? WHERE id=? AND status=?`, to, id, from)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ExpireCalls closes the open calls whose time is over at now and returns them.
func (s *Store) ExpireCalls(now time.Time) ([]Call, error) {
	rows, err := s.db.Query(`SELECT `+callCols+` FROM game_calls
		WHERE status='open' AND expires_at <= ?`, now.UTC().Format(callTimeLayout))
	if err != nil {
		return nil, err
	}
	var due []Call
	for rows.Next() {
		c, err := scanCall(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		due = append(due, *c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []Call
	for _, c := range due {
		ok, err := s.SetCallStatus(c.ID, "open", "expired")
		if err != nil {
			return out, err
		}
		if ok {
			c.Status = "expired"
			out = append(out, c)
		}
	}
	return out, nil
}
