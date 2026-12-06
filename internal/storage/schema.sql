CREATE TABLE IF NOT EXISTS chats (
    chat_id        INTEGER PRIMARY KEY,
    admin_id       INTEGER,
    tz             TEXT    NOT NULL DEFAULT 'Asia/Bishkek',
    daily_reminder INTEGER NOT NULL DEFAULT 1,        -- bool: send daily nudge
    daily_time     TEXT    NOT NULL DEFAULT '21:00',  -- HH:MM local
    min_players    INTEGER NOT NULL DEFAULT 2,        -- min participants for a game to count
    last_daily     TEXT,                              -- date (YYYY-MM-DD) of last daily nudge
    weekly_digest  INTEGER NOT NULL DEFAULT 1,        -- bool: send weekly digest
    last_weekly    TEXT,                              -- date (YYYY-MM-DD) of last digest
    created_at     TEXT    NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE IF NOT EXISTS players (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    chat_id     INTEGER NOT NULL,
    tg_id       INTEGER,                       -- Telegram user id (nullable)
    name        TEXT    NOT NULL,
    usdoku_nick TEXT,                          -- nickname used on usdoku (for auto-record)
    phrase      TEXT,                          -- /phrase: shown in bold under the player's wins
    phrase_gif  TEXT,                          -- /phrase gif: file_id of the GIF sent after a win
    phrase_audio TEXT,                         -- /phrase audio: kind:file_id of the sound sent after a win
    active      INTEGER NOT NULL DEFAULT 1,
    created_at  TEXT    NOT NULL DEFAULT (datetime('now')),
    UNIQUE(chat_id, tg_id)
);

CREATE TABLE IF NOT EXISTS seasons (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    chat_id      INTEGER NOT NULL,
    number       INTEGER NOT NULL,
    target       INTEGER NOT NULL DEFAULT 100,
    min_games    INTEGER NOT NULL DEFAULT 66,         -- games needed before the deadline may close it
    points_table TEXT    NOT NULL DEFAULT '[3,1,0]',  -- JSON array of ints
    status       TEXT    NOT NULL DEFAULT 'active',    -- active | archived
    winner_id    INTEGER,
    started_at   TEXT    NOT NULL DEFAULT (datetime('now')),
    deadline     TEXT,                            -- UTC; season also ends when this passes
    ended_at     TEXT,
    last_nudge   TEXT                             -- last mid-season post: "<kind>@<deadline>"
);

CREATE TABLE IF NOT EXISTS games (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    chat_id      INTEGER NOT NULL,
    season_id    INTEGER NOT NULL,
    status       TEXT    NOT NULL DEFAULT 'pending',   -- pending | completed
    difficulty   TEXT,
    mode         TEXT,
    usdoku_code  TEXT,
    reminded     INTEGER NOT NULL DEFAULT 0,           -- bool: event reminder sent
    deleted      INTEGER NOT NULL DEFAULT 0,           -- bool: soft-deleted (restorable)
    created_by   INTEGER,
    created_at   TEXT    NOT NULL DEFAULT (datetime('now')),
    completed_at TEXT,
    post_msg_id  INTEGER,                              -- the game's chat card message
    post_text    TEXT,                                 -- card base text (live lines append to it)
    post_kind    TEXT,                                 -- '' | invite
    puzzle       TEXT,                                 -- starting grid, 81 digits row by row, 0 = empty
    series_id    INTEGER,                              -- duel_series.id for a game of a best-of duel
    koth_id      INTEGER,                              -- koth_sessions.id for a King of the Hill bout
    tourney_id   INTEGER                               -- tournaments.id for a mini-tournament board
);

CREATE TABLE IF NOT EXISTS game_results (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    game_id   INTEGER NOT NULL,
    player_id INTEGER NOT NULL,
    rank      INTEGER NOT NULL,   -- 1-based finishing position
    points    INTEGER NOT NULL DEFAULT 0,
    duration_secs INTEGER,        -- solve time in seconds (auto-record only; NULL = unknown)
    UNIQUE(game_id, player_id)
);

CREATE INDEX IF NOT EXISTS idx_results_game ON game_results(game_id);
CREATE INDEX IF NOT EXISTS idx_games_season ON games(season_id, status);

CREATE TABLE IF NOT EXISTS game_rsvp (
    game_id   INTEGER NOT NULL,
    player_id INTEGER NOT NULL,
    PRIMARY KEY (game_id, player_id)
);

-- Optional engagement mechanics a chat can switch off in /settings. A missing
-- row means "on": features start enabled and only an explicit off is stored.
CREATE TABLE IF NOT EXISTS chat_features (
    chat_id INTEGER NOT NULL,
    feature TEXT    NOT NULL,
    enabled INTEGER NOT NULL,
    PRIMARY KEY (chat_id, feature)
);

-- What the habit mechanics showed and what players did with it, so their
-- effect can be measured from the database later (append-only).
CREATE TABLE IF NOT EXISTS bot_events (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    chat_id   INTEGER NOT NULL,
    game_id   INTEGER,
    player_id INTEGER,
    kind      TEXT    NOT NULL,
    detail    TEXT,
    at        TEXT    NOT NULL DEFAULT (datetime('now'))
);

CREATE INDEX IF NOT EXISTS idx_events_chat_kind ON bot_events(chat_id, kind);

-- A best-of duel (bo3/bo5): its games are ordinary duel games pointing here
-- through games.series_id.
CREATE TABLE IF NOT EXISTS duel_series (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    chat_id    INTEGER NOT NULL,
    a_id       INTEGER NOT NULL,                       -- challenger player id
    b_id       INTEGER NOT NULL,                       -- target player id
    best_of    INTEGER NOT NULL,
    difficulty TEXT    NOT NULL,
    status     TEXT    NOT NULL DEFAULT 'active',      -- active | done | abandoned | cancelled
    winner_id  INTEGER,
    created_at TEXT    NOT NULL DEFAULT (datetime('now'))
);

-- Bot-wide markers that belong to no chat (for example the week of the last
-- automatic backup to the owner).
CREATE TABLE IF NOT EXISTS bot_state (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- A call to play (/invite): everybody active at the moment of the call has to
-- answer «Играю» before the bot opens a room. game_call_votes holds that
-- snapshot of members, answer '' (not yet) | 'yes' | 'no', in call order.
CREATE TABLE IF NOT EXISTS game_calls (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    chat_id    INTEGER NOT NULL,
    created_by INTEGER NOT NULL,                       -- player id
    difficulty TEXT    NOT NULL,
    mode       TEXT    NOT NULL,
    msg_id     INTEGER,
    status     TEXT    NOT NULL DEFAULT 'open',        -- open | started | declined | cancelled | expired
    game_id    INTEGER,
    created_at TEXT    NOT NULL DEFAULT (datetime('now')),
    expires_at TEXT    NOT NULL                        -- UTC "2006-01-02 15:04:05"
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_one_open_call ON game_calls(chat_id) WHERE status='open';

CREATE TABLE IF NOT EXISTS game_call_votes (
    call_id   INTEGER NOT NULL,
    player_id INTEGER NOT NULL,
    answer    TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (call_id, player_id)
);

-- Asynchronous Daily Challenge (/daily): each player solves a personal room at
-- their own pace during the day; results settle at 22:00 local or once everyone finishes.
CREATE TABLE IF NOT EXISTS daily_challenges (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    chat_id    INTEGER NOT NULL,
    day        TEXT    NOT NULL,                     -- YYYY-MM-DD local
    difficulty TEXT    NOT NULL DEFAULT 'medium',
    mode       TEXT    NOT NULL DEFAULT 'hardcore',
    msg_id     INTEGER,
    status     TEXT    NOT NULL DEFAULT 'open',      -- open | closed
    created_at TEXT    NOT NULL DEFAULT (datetime('now')),
    UNIQUE(chat_id, day)
);

CREATE TABLE IF NOT EXISTS daily_runs (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    challenge_id  INTEGER NOT NULL,
    player_id     INTEGER NOT NULL,
    usdoku_code   TEXT    NOT NULL,
    status        TEXT    NOT NULL DEFAULT 'playing', -- playing | finished | dnf
    duration_secs INTEGER,
    started_at    TEXT    NOT NULL DEFAULT (datetime('now')),
    finished_at   TEXT,
    UNIQUE(challenge_id, player_id)
);

-- King of the Hill (/koth): rotating 1v1 duels where the winner stays on the throne.
CREATE TABLE IF NOT EXISTS koth_sessions (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    chat_id      INTEGER NOT NULL,
    difficulty   TEXT    NOT NULL DEFAULT 'medium',
    king_id      INTEGER NOT NULL,
    queue_json   TEXT    NOT NULL,                   -- JSON array of challenger player IDs
    defenses     INTEGER NOT NULL DEFAULT 0,
    best_king_id INTEGER,
    best_reign   INTEGER NOT NULL DEFAULT 0,
    status       TEXT    NOT NULL DEFAULT 'active',  -- active | done
    created_at   TEXT    NOT NULL DEFAULT (datetime('now')),
    updated_at   TEXT    NOT NULL DEFAULT (datetime('now'))
);

-- Evening Mini-Tournament / Escalation Ladder (/tourney): 3 seasonal boards in a row.
CREATE TABLE IF NOT EXISTS tournaments (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    chat_id     INTEGER NOT NULL,
    kind        TEXT    NOT NULL,                    -- gp3 | ladder | ladder_hard
    rounds_json TEXT    NOT NULL,                    -- JSON array of difficulties
    status      TEXT    NOT NULL DEFAULT 'active',   -- active | done | cancelled
    winner_id   INTEGER,
    created_at  TEXT    NOT NULL DEFAULT (datetime('now'))
);
