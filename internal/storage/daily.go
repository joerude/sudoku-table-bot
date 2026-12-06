package storage

import "database/sql"

// DailyChallenge is one chat's asynchronous daily board sprint for a local date.
type DailyChallenge struct {
	ID         int64
	ChatID     int64
	Day        string // YYYY-MM-DD in chat timezone
	Difficulty string
	Mode       string
	MsgID      sql.NullInt64
	Status     string // open | closed
}

// DailyRun is one player's attempt in a DailyChallenge.
type DailyRun struct {
	ID           int64
	ChallengeID  int64
	PlayerID     int64
	PlayerName   string
	UsdokuCode   string
	Status       string // playing | finished | dnf
	DurationSecs int    // 0 while playing or unknown
}

const dailyCols = `id, chat_id, day, difficulty, mode, msg_id, status`

func scanDaily(row interface{ Scan(...any) error }) (*DailyChallenge, error) {
	var d DailyChallenge
	err := row.Scan(&d.ID, &d.ChatID, &d.Day, &d.Difficulty, &d.Mode, &d.MsgID, &d.Status)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// GetOrCreateDaily returns today's daily challenge for a chat, creating it if absent.
func (s *Store) GetOrCreateDaily(chatID int64, day, difficulty, mode string) (*DailyChallenge, bool, error) {
	if existing, err := s.DailyForDay(chatID, day); err != nil || existing != nil {
		return existing, false, err
	}
	_, err := s.db.Exec(
		`INSERT OR IGNORE INTO daily_challenges(chat_id, day, difficulty, mode) VALUES(?,?,?,?)`,
		chatID, day, difficulty, mode)
	if err != nil {
		return nil, false, err
	}
	d, err := s.DailyForDay(chatID, day)
	return d, d != nil, err
}

// DailyForDay loads a chat's daily challenge for day (YYYY-MM-DD), nil if none.
func (s *Store) DailyForDay(chatID int64, day string) (*DailyChallenge, error) {
	return scanDaily(s.db.QueryRow(`SELECT `+dailyCols+` FROM daily_challenges WHERE chat_id=? AND day=?`, chatID, day))
}

// DailyByID fetches a daily challenge by id.
func (s *Store) DailyByID(id int64) (*DailyChallenge, error) {
	return scanDaily(s.db.QueryRow(`SELECT `+dailyCols+` FROM daily_challenges WHERE id=?`, id))
}

// SetDailyMsg saves the chat message id of the daily challenge card.
func (s *Store) SetDailyMsg(id, msgID int64) error {
	_, err := s.db.Exec(`UPDATE daily_challenges SET msg_id=? WHERE id=?`, msgID, id)
	return err
}

// CloseDaily atomically moves an open daily challenge to closed; false if already closed.
func (s *Store) CloseDaily(id int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE daily_challenges SET status='closed' WHERE id=? AND status='open'`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// OpenDailies lists every open daily challenge across all chats (for ticker & resume).
func (s *Store) OpenDailies() ([]DailyChallenge, error) {
	rows, err := s.db.Query(`SELECT ` + dailyCols + ` FROM daily_challenges WHERE status='open' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DailyChallenge
	for rows.Next() {
		var d DailyChallenge
		if err := rows.Scan(&d.ID, &d.ChatID, &d.Day, &d.Difficulty, &d.Mode, &d.MsgID, &d.Status); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DailyRunFor fetches one player's run in a daily challenge, nil if not started.
func (s *Store) DailyRunFor(challengeID, playerID int64) (*DailyRun, error) {
	var r DailyRun
	var dur sql.NullInt64
	err := s.db.QueryRow(`
		SELECT dr.id, dr.challenge_id, dr.player_id, p.name, dr.usdoku_code, dr.status, dr.duration_secs
		FROM daily_runs dr JOIN players p ON p.id = dr.player_id
		WHERE dr.challenge_id=? AND dr.player_id=?`, challengeID, playerID).
		Scan(&r.ID, &r.ChallengeID, &r.PlayerID, &r.PlayerName, &r.UsdokuCode, &r.Status, &dur)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.DurationSecs = int(dur.Int64)
	return &r, nil
}

// StartDailyRun creates a player's run for a daily challenge (no-op if already exists).
func (s *Store) StartDailyRun(challengeID, playerID int64, code string) (*DailyRun, bool, error) {
	res, err := s.db.Exec(
		`INSERT OR IGNORE INTO daily_runs(challenge_id, player_id, usdoku_code) VALUES(?,?,?)`,
		challengeID, playerID, code)
	if err != nil {
		return nil, false, err
	}
	n, _ := res.RowsAffected()
	run, err := s.DailyRunFor(challengeID, playerID)
	return run, n > 0, err
}

// FinishDailyRun marks a playing run as finished with its solve duration; false if already finished.
func (s *Store) FinishDailyRun(runID int64, secs int) (bool, error) {
	res, err := s.db.Exec(
		`UPDATE daily_runs SET status='finished', duration_secs=?, finished_at=datetime('now')
		 WHERE id=? AND status='playing'`, secs, runID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DailyRuns lists all runs of a challenge, fastest finishers first, then playing.
func (s *Store) DailyRuns(challengeID int64) ([]DailyRun, error) {
	rows, err := s.db.Query(`
		SELECT dr.id, dr.challenge_id, dr.player_id, p.name, dr.usdoku_code, dr.status, COALESCE(dr.duration_secs, 0)
		FROM daily_runs dr JOIN players p ON p.id = dr.player_id
		WHERE dr.challenge_id=?
		ORDER BY (dr.status <> 'finished'), COALESCE(dr.duration_secs, 999999), dr.id`, challengeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DailyRun
	for rows.Next() {
		var r DailyRun
		if err := rows.Scan(&r.ID, &r.ChallengeID, &r.PlayerID, &r.PlayerName, &r.UsdokuCode, &r.Status, &r.DurationSecs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ActiveDailyRuns lists every currently playing run in open challenges (for resume on restart).
func (s *Store) ActiveDailyRuns() ([]struct {
	ChatID int64
	Run    DailyRun
}, error) {
	rows, err := s.db.Query(`
		SELECT dc.chat_id, dr.id, dr.challenge_id, dr.player_id, p.name, dr.usdoku_code, dr.status, COALESCE(dr.duration_secs, 0)
		FROM daily_runs dr
		JOIN daily_challenges dc ON dc.id = dr.challenge_id
		JOIN players p ON p.id = dr.player_id
		WHERE dc.status='open' AND dr.status='playing'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []struct {
		ChatID int64
		Run    DailyRun
	}
	for rows.Next() {
		var item struct {
			ChatID int64
			Run    DailyRun
		}
		if err := rows.Scan(&item.ChatID, &item.Run.ID, &item.Run.ChallengeID, &item.Run.PlayerID,
			&item.Run.PlayerName, &item.Run.UsdokuCode, &item.Run.Status, &item.Run.DurationSecs); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
