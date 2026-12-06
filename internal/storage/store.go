// Package storage is the SQLite persistence layer: schema bootstrap + queries.
package storage

import (
	"database/sql"
	_ "embed"
	"fmt"

	_ "modernc.org/sqlite" // pure-Go SQLite driver (no CGO)
)

//go:embed schema.sql
var schemaSQL string

// Store wraps the database connection.
type Store struct {
	db *sql.DB
}

// Open opens (creating if needed) the SQLite database and applies the schema.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	// SQLite handles a single writer; one connection avoids "database is locked".
	db.SetMaxOpenConns(1)

	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA foreign_keys=ON",
		"PRAGMA busy_timeout=5000",
	} {
		if _, err := db.Exec(pragma); err != nil {
			return nil, fmt.Errorf("pragma %q: %w", pragma, err)
		}
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	migrate(db)
	return &Store{db: db}, nil
}

// migrate applies best-effort, idempotent column additions for databases created
// by older schema versions. "duplicate column" errors are expected and ignored.
func migrate(db *sql.DB) {
	for _, stmt := range []string{
		`ALTER TABLE players ADD COLUMN usdoku_nick TEXT`,
		`ALTER TABLE games ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE chats ADD COLUMN min_players INTEGER NOT NULL DEFAULT 2`,
		`ALTER TABLE game_results ADD COLUMN duration_secs INTEGER`,
		`ALTER TABLE players ADD COLUMN username TEXT`,
		`ALTER TABLE games ADD COLUMN duel_target_id INTEGER`,
		`UPDATE seasons SET status='archived'
		 WHERE status='active' AND id NOT IN (
		     SELECT id FROM (
		         SELECT s.id,
		                ROW_NUMBER() OVER (PARTITION BY s.chat_id
		                                   ORDER BY COUNT(g.id) DESC, s.id ASC) rn
		         FROM seasons s
		         LEFT JOIN games g
		                ON g.season_id = s.id AND g.status='completed' AND g.deleted=0
		         WHERE s.status='active'
		         GROUP BY s.id
		     ) WHERE rn = 1
		 )`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_one_active_season
		     ON seasons(chat_id) WHERE status='active'`,
		`ALTER TABLE chats ADD COLUMN weekly_digest INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE chats ADD COLUMN last_weekly TEXT`,
		`ALTER TABLE games ADD COLUMN accepted_at TEXT`, // duel: target pressed «Принять»
		`ALTER TABLE games ADD COLUMN declined_at TEXT`, // duel: target pressed «Отказ»
		// Calendar season end. Left NULL on purpose: the deadline depends on the
		// chat timezone, which this layer doesn't know — the reminder tick fills
		// it in on the next minute.
		`ALTER TABLE seasons ADD COLUMN deadline TEXT`,
		// Once-per-deadline marker for the "last week" / "final day" posts.
		`ALTER TABLE seasons ADD COLUMN last_nudge TEXT`,
		// The game's chat card (one message edited through the whole game).
		`ALTER TABLE games ADD COLUMN post_msg_id INTEGER`,
		`ALTER TABLE games ADD COLUMN post_text TEXT`,
		`ALTER TABLE games ADD COLUMN post_kind TEXT`,
		// A duel that was ever completed was answered: stamp it, so reopening it
		// (edit) cannot make it look like an unanswered challenge to the expiry.
		`UPDATE games SET accepted_at=COALESCE(accepted_at, completed_at, created_at)
		 WHERE duel_target_id IS NOT NULL AND status='completed' AND accepted_at IS NULL`,
		// Games floor for the calendar exit. Backfilled with the default for
		// archived seasons too (harmless, they are never evaluated again).
		`ALTER TABLE seasons ADD COLUMN min_games INTEGER NOT NULL DEFAULT 66`,
		// The usdoku starting grid (81 digits, 0 = empty), saved when the bot
		// first reads the board; feeds the post-game technique line.
		`ALTER TABLE games ADD COLUMN puzzle TEXT`,
		// Duel results belong to the two duelists only. Old auto-record also
		// wrote rows for room guests, which corrupted every duel stat (the
		// loser was picked as MAX() over all non-winners). Drop guest rows;
		// duels whose creator can't be mapped to a player are left alone.
		`DELETE FROM game_results WHERE id IN (
		     SELECT gr.id FROM game_results gr
		     JOIN games g ON g.id = gr.game_id
		     JOIN players cp ON cp.chat_id = g.chat_id AND cp.tg_id = g.created_by
		     WHERE g.duel_target_id IS NOT NULL
		       AND gr.player_id <> g.duel_target_id
		       AND gr.player_id <> cp.id
		 )`,
		// «Буду через…» on a room nobody joined: when and who, and whether the
		// reminder ping went out.
		`ALTER TABLE games ADD COLUMN meet_at TEXT`,
		`ALTER TABLE games ADD COLUMN meet_by INTEGER`,
		`ALTER TABLE games ADD COLUMN meet_done INTEGER NOT NULL DEFAULT 0`,
		// /phrase: the player's line under a win in the result post.
		`ALTER TABLE players ADD COLUMN phrase TEXT`,
		// /phrase gif: Telegram file_id of the GIF the bot sends after a win.
		`ALTER TABLE players ADD COLUMN phrase_gif TEXT`,
		// /phrase audio: the mp3 or voice note the bot sends after a win.
		`ALTER TABLE players ADD COLUMN phrase_audio TEXT`,
		// Best-of duels: the series a duel game belongs to (NULL = single duel).
		`ALTER TABLE games ADD COLUMN series_id INTEGER`,
		// King of the Hill session and Mini-Tournament links on games.
		`ALTER TABLE games ADD COLUMN koth_id INTEGER`,
		`ALTER TABLE games ADD COLUMN tourney_id INTEGER`,
	} {
		_, _ = db.Exec(stmt)
	}
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }
