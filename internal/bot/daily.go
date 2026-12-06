package bot

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

// Asynchronous Daily Challenge (/daily): each player gets a personal usdoku
// room of the day's difficulty and solves at any time before 22:00 local.
// Results live in daily_challenges/daily_runs, so a daily solve never blocks
// the chat's live seasonal games or duels.
const (
	cbDailyDiff  = "ddiff"  // payload: "<difficulty>" or "random"
	cbDailyPlay  = "dplay"  // payload: "<challengeID>"
	cbDailyCheck = "dcheck" // payload: "<challengeID>"

	dailyCloseTime    = "22:00"
	dailyWatchPoll    = 15 * time.Second
	dailyWatchTimeout = 3 * time.Hour
)

var (
	dailyWatchMu sync.Mutex
	dailyWatched = map[int64]bool{}
)

func markDailyWatch(runID int64) bool {
	dailyWatchMu.Lock()
	defer dailyWatchMu.Unlock()
	if dailyWatched[runID] {
		return false
	}
	dailyWatched[runID] = true
	return true
}

func unmarkDailyWatch(runID int64) {
	dailyWatchMu.Lock()
	delete(dailyWatched, runID)
	dailyWatchMu.Unlock()
}

// onDaily opens today's Daily Challenge card, or shows a difficulty picker if
// today's challenge has not been started yet and no difficulty was given.
func (b *Bot) onDaily(c tele.Context) error {
	if _, err := b.ensure(c); err != nil {
		return b.fail(c, "onDaily.ensure", err)
	}
	if len(c.Args()) > 0 {
		diff, mode := parseNewGameArgs(c.Args())
		return b.openDaily(c, diff, mode)
	}
	return b.showDailyPickerOrOpen(c)
}

func (b *Bot) onPlayDaily(c tele.Context) error {
	_ = c.Respond()
	return b.showDailyPickerOrOpen(c)
}

func (b *Bot) showDailyPickerOrOpen(c tele.Context) error {
	chatID := c.Chat().ID
	loc := loadLoc(b.chatTZ(chatID))
	day := time.Now().In(loc).Format("2006-01-02")
	if existing, err := b.st.DailyForDay(chatID, day); err == nil && existing != nil {
		return b.openDaily(c, existing.Difficulty, existing.Mode)
	}
	text := "🎯 <b>Доска дня</b>\nУ каждого своя комната, итоги в 22:00. Выбери сложность дня:"
	kb := dailyDiffKeyboard()
	if c.Callback() != nil && c.Callback().Message != nil {
		return c.Edit(text, kb)
	}
	return c.Send(text, kb)
}

func dailyDiffKeyboard() *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	m.Inline(
		m.Row(styled(m.Data("🟡 Medium (обычная)", cbDailyDiff, "medium"), styleSuccess)),
		m.Row(
			m.Data("🟢 Easy", cbDailyDiff, "easy"),
			m.Data("🔴 Hard", cbDailyDiff, "hard"),
			m.Data("💀 Extreme", cbDailyDiff, "extreme"),
		),
		m.Row(m.Data("🎲 Случайная сложность", cbDailyDiff, "random")),
		m.Row(m.Data("⬅️ Назад", cbPlayBack)),
	)
	return m
}

func (b *Bot) onDailyDiff(c tele.Context) error {
	diff := c.Data()
	if diff == "random" {
		diff = pickRandomDifficulty()
	} else if !validDifficulty[diff] {
		diff = "medium"
	}
	err := b.openDaily(c, diff, "hardcore")
	_ = c.Respond()
	return err
}

func (b *Bot) openDaily(c tele.Context, difficulty, mode string) error {
	chatID := c.Chat().ID
	loc := loadLoc(b.chatTZ(chatID))
	day := time.Now().In(loc).Format("2006-01-02")
	d, _, err := b.st.GetOrCreateDaily(chatID, day, difficulty, mode)
	if err != nil {
		return b.fail(c, "openDaily.create", err)
	}
	runs, err := b.st.DailyRuns(d.ID)
	if err != nil {
		return b.fail(c, "openDaily.runs", err)
	}
	text := dailyCardText(d, runs)
	var kb *tele.ReplyMarkup
	if d.Status == "open" {
		kb = dailyKeyboard(d.ID)
	}
	var msg *tele.Message
	if c.Callback() != nil && c.Callback().Message != nil {
		if err := c.Edit(text, kb); err == nil {
			msg = c.Callback().Message
		}
	}
	if msg == nil {
		if kb != nil {
			msg, err = b.tb.Send(c.Chat(), text, kb)
		} else {
			msg, err = b.tb.Send(c.Chat(), text)
		}
		if err != nil {
			return err
		}
	}
	if err := b.st.SetDailyMsg(d.ID, int64(msg.ID)); err != nil {
		log.Printf("openDaily.msg: %v", err)
	}
	return nil
}

func dailyKeyboard(challengeID int64) *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	m.Inline(
		m.Row(styled(m.Data("▶ Решить доску дня", cbDailyPlay, gid(challengeID)), styleSuccess)),
		m.Row(m.Data("🔄 Обновить", cbDailyCheck, gid(challengeID))),
	)
	return m
}

func dailyDateLabel(day string) string {
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		return day
	}
	return fmt.Sprintf("%d %s", t.Day(), ruMonthsGen[int(t.Month())-1])
}

// dailyCardText renders the daily challenge card (open or closed).
func dailyCardText(d *storage.DailyChallenge, runs []storage.DailyRun) string {
	var b strings.Builder
	title := "🎯 <b>Доска дня</b>"
	if d.Status == "closed" {
		title = "🏆 <b>Итоги доски дня</b>"
	}
	fmt.Fprintf(&b, "%s · %s · %s\n", title, titleCase(d.Difficulty), dailyDateLabel(d.Day))
	if d.Status == "open" {
		fmt.Fprintf(&b, "Каждый решает в удобное время · итоги в %s\n", dailyCloseTime)
	}
	if len(runs) == 0 {
		if d.Status == "open" {
			b.WriteString("\nПока никто не стартовал. Жми кнопку ниже, чтобы получить свою комнату.")
		} else {
			b.WriteString("\nСегодня никто не успел решить доску.")
		}
		return b.String()
	}

	b.WriteString("\n")
	var finished []storage.DailyRun
	var playing []string
	for _, r := range runs {
		if r.Status == "finished" {
			finished = append(finished, r)
		} else {
			playing = append(playing, r.PlayerName)
		}
	}
	if len(finished) > 0 {
		cells := make([][]string, len(finished))
		for i, r := range finished {
			t := "финиш"
			if r.DurationSecs > 0 {
				t = fmtDuration(r.DurationSecs)
			}
			cells[i] = []string{clipRunes(r.PlayerName, raceNameMax), t}
		}
		al := alignRows(cells, 1)
		for i := range finished {
			b.WriteString(medal(i+1) + " " + codeRow(al[i]) + "\n")
		}
	}
	if len(playing) > 0 && d.Status == "open" {
		fmt.Fprintf(&b, "⏳ Решают: %s\n", escJoin(playing))
	}
	if d.Status == "closed" && len(finished) > 0 {
		fmt.Fprintf(&b, "\n👑 Чемпион дня: <b>%s</b>", esc(finished[0].PlayerName))
		if finished[0].DurationSecs > 0 {
			fmt.Fprintf(&b, " · %s", fmtDuration(finished[0].DurationSecs))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// onDailyPlay gives the tapping player their personal usdoku room for today's challenge.
func (b *Bot) onDailyPlay(c tele.Context) error {
	d, err := b.st.DailyByID(parseID(c.Data()))
	if err != nil {
		return b.fail(c, "onDailyPlay.daily", err)
	}
	if d == nil || d.Status != "open" {
		return c.Respond(&tele.CallbackResponse{Text: "Доска дня уже закрыта"})
	}
	me := realSender(c)
	if me == nil {
		return c.Respond(&tele.CallbackResponse{Text: "Не вижу кто ты"})
	}
	player, err := b.st.PlayerByTg(d.ChatID, me.ID)
	if err != nil {
		return b.fail(c, "onDailyPlay.player", err)
	}
	if player == nil {
		return c.Respond(&tele.CallbackResponse{Text: guardJoinFirst})
	}
	existing, err := b.st.DailyRunFor(d.ID, player.ID)
	if err != nil {
		return b.fail(c, "onDailyPlay.existing", err)
	}
	if existing != nil {
		if existing.Status == "finished" {
			msg := "Ты уже прошёл сегодняшнюю доску"
			if existing.DurationSecs > 0 {
				msg += " (" + fmtDuration(existing.DurationSecs) + ")"
			}
			return c.Respond(&tele.CallbackResponse{Text: msg})
		}
		return b.ephemeral(c, fmt.Sprintf("🎯 Твоя комната доски дня уже открыта:\nhttps://www.usdoku.com/%s\n\nЗаходи и решай, время запишется автоматически.", esc(existing.UsdokuCode)))
	}
	if !player.UsdokuNick.Valid || player.UsdokuNick.String == "" {
		return b.ephemeral(c, "Для авто-учёта времени доски дня сначала задай ник: <code>/setnick ТвойНик</code>")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	code, err := b.ud.Create(ctx, d.Difficulty, d.Mode, "private")
	if err != nil {
		log.Printf("onDailyPlay.create: %v", err)
		return c.Respond(&tele.CallbackResponse{Text: "usdoku не ответил, попробуй через секунду"})
	}
	run, created, err := b.st.StartDailyRun(d.ID, player.ID, code)
	if err != nil {
		return b.fail(c, "onDailyPlay.start", err)
	}
	if created {
		go b.watchDailyRun(d.ChatID, *run)
		b.refreshDailyCard(d.ID)
	}
	return b.ephemeral(c, fmt.Sprintf("🎯 Твоя комната доски дня (%s):\nhttps://www.usdoku.com/%s\n\nКогда закончишь, бот сам запишет время и обновит таблицу дня.", titleCase(d.Difficulty), esc(run.UsdokuCode)))
}

// onDailyCheck pulls fresh status for every playing run in the daily challenge.
func (b *Bot) onDailyCheck(c tele.Context) error {
	d, err := b.st.DailyByID(parseID(c.Data()))
	if err != nil {
		return b.fail(c, "onDailyCheck.daily", err)
	}
	if d == nil {
		return c.Respond(&tele.CallbackResponse{Text: "Доска дня не найдена"})
	}
	if d.Status == "open" {
		runs, err := b.st.DailyRuns(d.ID)
		if err == nil {
			for _, r := range runs {
				if r.Status == "playing" {
					b.pollDailyRunOnce(d.ChatID, r)
				}
			}
		}
	}
	b.refreshDailyCard(d.ID)
	return c.Respond(&tele.CallbackResponse{Text: "Обновлено"})
}

// pollDailyRunOnce checks usdoku once for a single player's daily run.
func (b *Bot) pollDailyRunOnce(chatID int64, run storage.DailyRun) bool {
	if b.ud == nil || run.UsdokuCode == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	info, err := b.ud.Info(ctx, run.UsdokuCode)
	if err != nil {
		return false
	}
	for _, p := range info.FinishOrder() {
		pl, err := b.st.PlayerByNick(chatID, p.Name)
		if err != nil || pl == nil || pl.ID != run.PlayerID {
			continue
		}
		secs := int(p.SolveSeconds(info.Info.StartedAt))
		won, err := b.st.FinishDailyRun(run.ID, secs)
		if err != nil {
			log.Printf("pollDailyRunOnce.finish: %v", err)
			return false
		}
		if won {
			log.Printf("🎯 daily run %d finished by %s in %ds", run.ID, run.PlayerName, secs)
			b.afterDailyFinish(run.ChallengeID, run.PlayerID, secs)
		}
		return true
	}
	return false
}

// watchDailyRun polls usdoku until the player finishes or the challenge closes.
func (b *Bot) watchDailyRun(chatID int64, run storage.DailyRun) {
	if !markDailyWatch(run.ID) {
		return
	}
	defer unmarkDailyWatch(run.ID)
	deadline := time.Now().Add(dailyWatchTimeout)
	for time.Now().Before(deadline) {
		d, err := b.st.DailyByID(run.ChallengeID)
		if err != nil || d == nil || d.Status != "open" {
			return
		}
		cur, err := b.st.DailyRunFor(run.ChallengeID, run.PlayerID)
		if err != nil || cur == nil || cur.Status != "playing" {
			return
		}
		if b.pollDailyRunOnce(chatID, *cur) {
			return
		}
		time.Sleep(dailyWatchPoll)
	}
}

// resumeDailyWatches restarts daily watchers after a bot restart.
func (b *Bot) resumeDailyWatches() {
	runs, err := b.st.ActiveDailyRuns()
	if err != nil {
		log.Printf("resumeDailyWatches: %v", err)
		return
	}
	for _, item := range runs {
		go b.watchDailyRun(item.ChatID, item.Run)
	}
}

// afterDailyFinish refreshes the daily card and closes the challenge early if
// every active player in the chat has finished; otherwise posts a silent new-leader
// banner if the finisher set the fastest time of the day.
func (b *Bot) afterDailyFinish(challengeID, finisherPlayerID int64, secs int) {
	d, err := b.st.DailyByID(challengeID)
	if err != nil || d == nil || d.Status != "open" {
		return
	}
	players, err := b.st.ListPlayers(d.ChatID)
	if err != nil {
		b.refreshDailyCard(challengeID)
		return
	}
	runs, err := b.st.DailyRuns(challengeID)
	if err != nil {
		return
	}
	finished := 0
	for _, r := range runs {
		if r.Status == "finished" {
			finished++
		}
	}
	if len(players) >= 2 && finished >= len(players) {
		b.closeAndAnnounceDaily(d)
		return
	}
	b.refreshDailyCard(challengeID)
	b.postDailyLeaderPulse(d, runs, finisherPlayerID, secs)
}

func (b *Bot) refreshDailyCard(challengeID int64) {
	d, err := b.st.DailyByID(challengeID)
	if err != nil || d == nil || !d.MsgID.Valid || b.tb == nil {
		return
	}
	runs, err := b.st.DailyRuns(challengeID)
	if err != nil {
		return
	}
	var kb *tele.ReplyMarkup
	if d.Status == "open" {
		kb = dailyKeyboard(d.ID)
	}
	if err := b.editPost(d.ChatID, d.MsgID.Int64, dailyCardText(d, runs), kb); err != nil {
		log.Printf("refreshDailyCard %d: %v", challengeID, err)
	}
}

// closeAndAnnounceDaily closes an open daily challenge, retires its card, and
// posts the final podium when at least one player finished.
func (b *Bot) closeAndAnnounceDaily(d *storage.DailyChallenge) {
	won, err := b.st.CloseDaily(d.ID)
	if err != nil || !won {
		return
	}
	d.Status = "closed"
	runs, err := b.st.DailyRuns(d.ID)
	if err != nil {
		log.Printf("closeAndAnnounceDaily.runs: %v", err)
		return
	}
	text := dailyCardText(d, runs)
	if d.MsgID.Valid && b.tb != nil {
		_ = b.editPost(d.ChatID, d.MsgID.Int64, text, nil)
	}
	finished := 0
	for _, r := range runs {
		if r.Status == "finished" {
			finished++
		}
	}
	if finished > 0 {
		b.postChat(d.ChatID, text)
	}
}

// settleDailyChallenges is the reminder ticker step that closes open daily
// challenges once 22:00 local passes (or on a subsequent calendar day).
func (b *Bot) settleDailyChallenges() {
	open, err := b.st.OpenDailies()
	if err != nil {
		log.Printf("settleDailyChallenges: %v", err)
		return
	}
	now := time.Now()
	for i := range open {
		d := &open[i]
		loc := loadLoc(b.chatTZ(d.ChatID))
		local := now.In(loc)
		today := local.Format("2006-01-02")
		if d.Day < today || (d.Day == today && local.Format("15:04") >= dailyCloseTime) {
			b.closeAndAnnounceDaily(d)
		}
	}
}
