// Package bot wires Telegram handlers to the storage layer.
package bot

import (
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
	"github.com/joerude/sudoku-bot-telegram/internal/usdoku"
)

// Bot is the running Telegram bot.
type Bot struct {
	tb     *tele.Bot
	st     *storage.Store
	ud     *usdoku.Client
	dbPath string
	// ownerID is the Telegram id allowed to /backup and /restore anywhere (0 = unset).
	ownerID int64
	// botAdmins caches whether the bot is an admin per chat (ephemeral replies).
	botAdmins botAdminCache
}

// New constructs a Bot using long-polling.
func New(token string, pollTimeout time.Duration, st *storage.Store, dbPath string, ownerID int64) (*Bot, error) {
	tb, err := tele.NewBot(tele.Settings{
		Token:     token,
		Poller:    &tele.LongPoller{Timeout: pollTimeout},
		ParseMode: tele.ModeHTML,
	})
	if err != nil {
		return nil, err
	}
	b := &Bot{tb: tb, st: st, ud: usdoku.New(), dbPath: dbPath, ownerID: ownerID}
	tb.Use(logUpdate, b.privateGate)
	b.routes()
	return b, nil
}

// Stop stops the poller so main can close the database cleanly.
func (b *Bot) Stop() { b.tb.Stop() }

// logUpdate logs every incoming command and button press in a readable form,
// e.g.  "▶ joerude · /newgame medium"  or  "⚡ joerude · pick(12:5)".
func logUpdate(next tele.HandlerFunc) tele.HandlerFunc {
	return func(c tele.Context) error {
		switch {
		case c.Callback() != nil:
			cb := c.Callback()
			data := cb.Data
			if data != "" {
				data = "(" + data + ")"
			}
			log.Printf("⚡ %s · %s%s", senderName(c), cb.Unique, data)
		case c.Message() != nil:
			if text := c.Message().Text; text != "" {
				log.Printf("▶ %s · %s", senderName(c), text)
			}
		}
		return next(c)
	}
}

// senderName returns a short, human label for who triggered an update.
func senderName(c tele.Context) string {
	u := c.Sender()
	if u == nil {
		return "?"
	}
	if u.Username != "" {
		return "@" + u.Username
	}
	if u.FirstName != "" {
		return u.FirstName
	}
	return "id" + strconv.FormatInt(u.ID, 10)
}

// Start launches the reminder loop, resumes game watchers, and begins polling.
func (b *Bot) Start() {
	go b.runReminders()
	b.resumeWatches()
	b.resumeDailyWatches()
	for _, m := range commandMenus() {
		if err := b.tb.SetCommands(m.cmds, m.scope); err != nil {
			log.Printf("set commands (%s): %v", m.scope.Type, err)
		}
	}
	log.Println("bot started")
	b.tb.Start()
}

// commandMenu is one "/" button menu and the Telegram scope it applies to.
type commandMenu struct {
	scope tele.CommandScope
	cmds  []tele.Command
}

// commandMenus lists the menus to register at start: a short one for everyone
// in groups, a longer one for group admins, a minimal one in private chats (the
// bot lives in the group). Telegram picks the narrowest matching scope.
func commandMenus() []commandMenu {
	return []commandMenu{
		{tele.CommandScope{Type: tele.CommandScopeDefault}, markEphemeral(groupCommands())},
		{tele.CommandScope{Type: tele.CommandScopeAllPrivateChats}, markEphemeral(privateCommands())},
		{tele.CommandScope{Type: tele.CommandScopeAllGroupChats}, markEphemeral(groupCommands())},
		{tele.CommandScope{Type: tele.CommandScopeAllChatAdmin}, markEphemeral(adminCommands())},
	}
}

// ephemeralCommands are sent invisibly to the rest of the chat (is_ephemeral in
// the menu). Their handlers see EphemeralMessageID and answer the sender alone.
var ephemeralCommands = []string{"help", "learn", "setnick", "me", "phrase"}

// markEphemeral sets IsEphemeral on the menu entries listed in ephemeralCommands.
func markEphemeral(cmds []tele.Command) []tele.Command {
	for i := range cmds {
		cmds[i].IsEphemeral = slices.Contains(ephemeralCommands, cmds[i].Text)
	}
	return cmds
}

// groupCommands is the menu every group member sees. /players, /join and the
// rest still work, they are just not advertised.
func groupCommands() []tele.Command {
	return []tele.Command{
		{Text: "play", Description: "новая игра, дуэль, режимы или позвать всех"},
		{Text: "daily", Description: "доска дня (личная комната, итоги в 22:00)"},
		{Text: "koth", Description: "царь горы (дуэли на выбывание, трон)"},
		{Text: "tourney", Description: "мини-турнир вечера (гран-при или лесенка)"},
		{Text: "quests", Description: "недельные вызовы лиги"},
		{Text: "stats", Description: "таблица, профили, скорость, рекорды, дуэли"},
		{Text: "me", Description: "мой профиль (виден только мне)"},
		{Text: "rating", Description: "рейтинг игроков и вечная корона"},
		{Text: "setnick", Description: "ник на usdoku (регистрирует и включает авто-учёт)"},
		{Text: "phrase", Description: "моя фраза, гифка или звук после победы"},
		{Text: "learn", Description: "справочник техник решения"},
		{Text: "help", Description: "справка и все команды"},
	}
}

// adminCommands is the group menu plus the admin-only commands.
func adminCommands() []tele.Command {
	return append(groupCommands(),
		tele.Command{Text: "settings", Description: "настройки: порог, очки, напоминания"},
		tele.Command{Text: "removeplayer", Description: "убрать игрока"},
		tele.Command{Text: "backup", Description: "скачать базу"},
	)
}

// privateCommands is the menu in a private chat with the bot.
func privateCommands() []tele.Command {
	return []tele.Command{
		{Text: "help", Description: "справка"},
		{Text: "learn", Description: "справочник техник решения"},
	}
}

// knownCommands lists every command routes() registers, for "did you mean"
// hints on a mistyped command. TestKnownCommandsMatchRoutes keeps it in sync.
var knownCommands = []string{
	"start", "help", "join", "setnick", "phrase", "players", "removeplayer", "export",
	"play", "newgame", "code", "result", "duel", "invite", "learn",
	"stats", "duels", "status", "season", "me", "rating", "history", "speed",
	"weekly", "settings", "backup", "board", "metrics", "quests",
	"daily", "koth", "tourney",
}

func (b *Bot) routes() {
	b.tb.Handle("/start", b.onStart)
	b.tb.Handle("/help", b.onHelp)
	b.tb.Handle("/join", b.onJoin)
	b.tb.Handle("/setnick", b.onSetNick)
	b.tb.Handle("/phrase", b.onPhrase)
	b.tb.Handle("/players", b.onPlayers)
	b.tb.Handle("/removeplayer", b.onRemovePlayer)
	b.tb.Handle("/export", b.onExport)

	b.tb.Handle("/play", b.onPlay)
	b.tb.Handle(&tele.Btn{Unique: cbPlayGame}, b.onPlayGame)
	b.tb.Handle(&tele.Btn{Unique: cbPlayDiff}, b.onPlayDiff)
	b.tb.Handle(&tele.Btn{Unique: cbPlayDuel}, b.onPlayDuel)
	b.tb.Handle(&tele.Btn{Unique: cbPlayInvite}, b.onPlayInvite)
	b.tb.Handle(&tele.Btn{Unique: cbPlayDaily}, b.onPlayDaily)
	b.tb.Handle(&tele.Btn{Unique: cbPlayKoth}, b.onPlayKoth)
	b.tb.Handle(&tele.Btn{Unique: cbPlayTourney}, b.onPlayTourney)
	b.tb.Handle(&tele.Btn{Unique: cbPlayBack}, b.onPlayBack)
	b.tb.Handle(&tele.Btn{Unique: cbProfileDuel}, b.onProfileDuel)

	b.tb.Handle("/daily", b.onDaily)
	b.tb.Handle(&tele.Btn{Unique: cbDailyDiff}, b.onDailyDiff)
	b.tb.Handle(&tele.Btn{Unique: cbDailyPlay}, b.onDailyPlay)
	b.tb.Handle(&tele.Btn{Unique: cbDailyCheck}, b.onDailyCheck)

	b.tb.Handle("/koth", b.onKoth)
	b.tb.Handle(&tele.Btn{Unique: cbKothDiff}, b.onKothDiff)
	b.tb.Handle(&tele.Btn{Unique: cbKothNext}, b.onKothNext)
	b.tb.Handle(&tele.Btn{Unique: cbKothStop}, b.onKothStop)

	b.tb.Handle("/tourney", b.onTourney)
	b.tb.Handle(&tele.Btn{Unique: cbTourneyStart}, b.onTourneyStart)
	b.tb.Handle(&tele.Btn{Unique: cbTourneyNext}, b.onTourneyNext)
	b.tb.Handle(&tele.Btn{Unique: cbTourneyStop}, b.onTourneyStop)

	b.tb.Handle("/newgame", b.onNewGame)
	b.tb.Handle("/code", b.onSetCode)
	b.tb.Handle("/result", b.onResult)
	b.tb.Handle("/duel", b.onDuel)
	b.tb.Handle(&tele.Btn{Unique: cbDuelPick}, b.onDuelPick)
	b.tb.Handle(&tele.Btn{Unique: cbDuelCancel}, b.onDuelCancel)
	b.tb.Handle(&tele.Btn{Unique: cbDuelBack}, b.onDuelBack)
	b.tb.Handle(&tele.Btn{Unique: cbQuickDuel}, b.onQuickDuel)
	b.tb.Handle(&tele.Btn{Unique: cbSeriesNext}, b.onSeriesNext)
	b.tb.Handle(&tele.Btn{Unique: cbAccept}, b.onAccept)
	b.tb.Handle(&tele.Btn{Unique: cbDecline}, b.onDecline)
	b.tb.Handle(&tele.Btn{Unique: cbRevoke}, b.onRevoke)
	b.tb.Handle(&tele.Btn{Unique: cbRematch}, b.onRematch)
	b.tb.Handle("/invite", b.onInvite)
	b.tb.Handle(&tele.Btn{Unique: cbJoinIn}, b.onJoinIn)
	b.tb.Handle(&tele.Btn{Unique: cbCallYes}, b.onCallYes)
	b.tb.Handle(&tele.Btn{Unique: cbCallNo}, b.onCallNo)
	b.tb.Handle(&tele.Btn{Unique: cbCallAgain}, b.onCallAgain)

	b.tb.Handle("/learn", b.onLearn)
	b.tb.Handle(&tele.Btn{Unique: cbLearnRoot}, b.onLearnRoot)
	b.tb.Handle(&tele.Btn{Unique: cbLearnTier}, b.onLearnTier)
	b.tb.Handle(&tele.Btn{Unique: cbLearnTech}, b.onLearnTech)
	b.tb.Handle(&tele.Btn{Unique: cbLearnRand}, b.onLearnRandom)
	b.tb.Handle(&tele.Btn{Unique: cbBoardTech}, b.onBoardTech)

	b.tb.Handle("/stats", b.onStats)
	b.tb.Handle(&tele.Btn{Unique: cbStatsTab}, b.onStatsTab)
	b.tb.Handle(&tele.Btn{Unique: cbRaceChart}, b.onRaceChart)
	b.tb.Handle(&tele.Btn{Unique: cbRatingChart}, b.onRatingChart)
	b.tb.Handle(&tele.Btn{Unique: cbCalendar}, b.onCalendar)
	b.tb.Handle(&tele.Btn{Unique: cbPoster}, b.onPoster)

	b.tb.Handle("/duels", b.onDuelsHub)
	b.tb.Handle("/status", b.onStatus)
	b.tb.Handle("/season", b.onSeason)
	b.tb.Handle(&tele.Btn{Unique: cbSeasonView}, b.onSeasonView)
	b.tb.Handle("/me", b.onMe)
	b.tb.Handle("/rating", b.onRating)
	b.tb.Handle("/history", b.onHistory)
	b.tb.Handle("/board", b.onBoard)
	b.tb.Handle("/speed", b.onSpeed)
	b.tb.Handle("/weekly", b.onWeekly)
	b.tb.Handle("/settings", b.onSettings)
	b.tb.Handle("/backup", b.onBackup)
	b.tb.Handle("/metrics", b.onMetrics)
	b.tb.Handle("/quests", b.onQuests)

	b.tb.Handle(&tele.Btn{Unique: cbPick}, b.onPick)
	b.tb.Handle(&tele.Btn{Unique: cbUndo}, b.onUndoPick)
	b.tb.Handle(&tele.Btn{Unique: cbCancel}, b.onCancelRecord)
	b.tb.Handle(&tele.Btn{Unique: cbDone}, b.onDone)
	b.tb.Handle(&tele.Btn{Unique: cbDoneDNF}, b.onDoneDNF)
	b.tb.Handle(&tele.Btn{Unique: cbReset}, b.onReset)
	b.tb.Handle(&tele.Btn{Unique: cbEdit}, b.onEdit)
	b.tb.Handle(&tele.Btn{Unique: cbDel}, b.onDeleteAsk)
	b.tb.Handle(&tele.Btn{Unique: cbDelY}, b.onDeleteConfirm)
	b.tb.Handle(&tele.Btn{Unique: cbDelN}, b.onDeleteCancel)
	b.tb.Handle(&tele.Btn{Unique: cbUndel}, b.onRestore)
	b.tb.Handle(&tele.Btn{Unique: cbRec}, b.onRecord)
	b.tb.Handle(&tele.Btn{Unique: cbClaimNick}, b.onClaimNick)
	b.registerGameCardRoutes()

	b.tb.Handle(&tele.Btn{Unique: cbQGame}, b.onQuickPlay)
	b.tb.Handle(&tele.Btn{Unique: cbQStatus}, b.onQuickStatus)
	b.tb.Handle(&tele.Btn{Unique: cbQMe}, b.onQuickMe)
	b.tb.Handle(&tele.Btn{Unique: cbQHelp}, b.onQuickHelp)

	b.tb.Handle(tele.OnAddedToGroup, b.onAddedToGroup)
	b.tb.Handle(tele.OnText, b.onText)
	b.tb.Handle(tele.OnDocument, b.onDocument)
	b.tb.Handle(tele.OnAnimation, b.onAnimation)
	b.tb.Handle(tele.OnAudio, b.onAudioOrVoice)
	b.tb.Handle(tele.OnVoice, b.onAudioOrVoice)
}

// ensure guarantees a chat row + active season exist, returning the season. A
// private chat has no league: nothing is created and the season is nil (the
// private gate lets only handlers that ignore the season get that far).
func (b *Bot) ensure(c tele.Context) (*storage.Season, error) {
	if isPrivate(c) {
		return nil, nil
	}
	chatID := c.Chat().ID
	adminID := int64(0)
	if u := realSender(c); u != nil {
		adminID = u.ID
	}
	if err := b.st.EnsureChat(chatID, adminID); err != nil {
		return nil, err
	}
	return b.st.ActiveSeason(chatID)
}

// realSender returns the human who sent the update, or nil for bot/anonymous
// senders. Anonymous group admins arrive as @GroupAnonymousBot (name "Group"),
// which must not be registered as a player.
func realSender(c tele.Context) *tele.User {
	u := c.Sender()
	if u == nil || u.IsBot {
		return nil
	}
	return u
}

// scheduleDelete removes the given messages after d (best-effort; survives only
// while the process is up — a restart drops pending deletes, which is fine for a
// 20s TTL).
func (b *Bot) scheduleDelete(d time.Duration, msgs ...*tele.Message) {
	time.AfterFunc(d, func() {
		for _, m := range msgs {
			if m == nil {
				continue
			}
			if err := b.tb.Delete(m); err != nil {
				log.Printf("ephemeral delete: %v", err)
			}
		}
	})
}

// fail logs an error and tells the user something went wrong: a toast on a
// button press (no chat message), a self-deleting message for a command.
func (b *Bot) fail(c tele.Context, where string, err error) error {
	log.Printf("%s: %v", where, err)
	if c.Callback() != nil {
		return c.Respond(&tele.CallbackResponse{Text: guardFailToast})
	}
	return b.ephemeral(c, guardFailText)
}

// parseID reads an int64 from callback payload (whole string or before ':').
func parseID(s string) int64 {
	if i := strings.IndexByte(s, ':'); i >= 0 {
		s = s[:i]
	}
	v, _ := strconv.ParseInt(s, 10, 64)
	return v
}

// parseIDOrigin reads "<gameID>" or "<gameID>:<origin>" from a callback
// payload, where origin is the pending-conflict continuation (e.g. "duel:hard").
func parseIDOrigin(s string) (int64, string) {
	parts := strings.SplitN(s, ":", 2)
	id, _ := strconv.ParseInt(parts[0], 10, 64)
	if len(parts) == 2 {
		return id, parts[1]
	}
	return id, ""
}

// parsePair reads "<a>:<b>" from a callback payload.
func parsePair(s string) (int64, int64) {
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 {
		return 0, 0
	}
	a, _ := strconv.ParseInt(parts[0], 10, 64)
	bb, _ := strconv.ParseInt(parts[1], 10, 64)
	return a, bb
}
