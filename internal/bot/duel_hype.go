package bot

import (
	"bytes"
	_ "embed"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/chart"
	"github.com/joerude/sudoku-bot-telegram/internal/domain"
	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

//go:embed assets/duel_gong.m4a
var duelGongM4A []byte

//go:embed assets/duel_fanfare.m4a
var duelFanfareM4A []byte

// featDuelHype controls duel engagement mechanics: UFC-style fight posters,
// boxing ring bell / custom duel audio, Lineal Duel Belt, 1-tap 1v1 rematch
// button under close seasonal games, and duel drought nudges.
const featDuelHype = "duelhype"

const (
	cbQuickDuel = "qduel" // payload: "<difficulty>:<p1ID>:<p2ID>"
	evBeltAlert = "duel_belt_alert"

	duelQuickMaxGapSecs = 25 // 1st vs 2nd gap that unlocks 1-tap «⚔️ 1v1» button
	duelDroughtDays     = 7  // days without a duel before evening nudge mentions it
)

func duelAudioStateKey(chatID int64) string {
	return fmt.Sprintf("duel_audio:%d", chatID)
}

// duelBelt computes the chat's current Lineal Duel Belt state purely from duel history.
func (b *Bot) duelBelt(chatID int64) domain.DuelBelt {
	pairs, err := b.st.DuelPairs(chatID)
	if err != nil {
		log.Printf("duelBelt.pairs: %v", err)
		return domain.DuelBelt{}
	}
	bouts := make([]domain.DuelBout, len(pairs))
	for i, p := range pairs {
		bouts[i] = domain.DuelBout{GameID: p.GameID, WinnerID: p.WinnerID, LoserID: p.LoserID}
	}
	return domain.ComputeDuelBelt(bouts, b.activePlayerSet(chatID))
}

// isBeltFight reports whether a duel between aID and bID has the Lineal Duel Belt
// on the line (vacant belt, or either duelist is the reigning champion).
func isBeltFight(belt domain.DuelBelt, aID, bID int64) bool {
	return belt.HolderID == 0 || belt.HolderID == aID || belt.HolderID == bID
}

// duelBeltChallengeLine returns the belt hype line shown on a duel challenge card.
func duelBeltChallengeLine(belt domain.DuelBelt, aID, bID int64, names map[int64]string) string {
	if !isBeltFight(belt, aID, bID) {
		return ""
	}
	if belt.HolderID == 0 {
		return "🥋 <b>На кону вакантный Пояс дуэлей</b>"
	}
	holder := names[belt.HolderID]
	if holder == "" {
		holder = "чемпион"
	}
	line := fmt.Sprintf("🥋 <b>Бой за Пояс дуэлей</b> · чемпион: <b>%s</b>", esc(holder))
	if belt.Defenses > 0 {
		line += fmt.Sprintf(" (защит: %d)", belt.Defenses)
	}
	return line
}

// duelBeltPanelLine returns the belt header line for the /stats -> Duels tab.
func (b *Bot) duelBeltPanelLine(chatID int64) string {
	if !b.featureOn(chatID, featDuelHype) {
		return ""
	}
	belt := b.duelBelt(chatID)
	if belt.HolderID == 0 {
		return "🥋 <b>Пояс дуэлей:</b> пока вакантный · первая дуэль коронует чемпиона\n\n"
	}
	names, _ := b.st.PlayerNames(chatID)
	holder := names[belt.HolderID]
	if holder == "" {
		return ""
	}
	if belt.Defenses > 0 {
		return fmt.Sprintf("🥋 <b>Пояс дуэлей:</b> <b>%s</b> · защит: %d\n\n", esc(holder), belt.Defenses)
	}
	return fmt.Sprintf("🥋 <b>Пояс дуэлей:</b> <b>%s</b>\n\n", esc(holder))
}

// duelBeltFooter adds an inline belt status line under a completed duel's result.
func (b *Bot) duelBeltFooter(game *storage.Game) string {
	if !b.featureOn(game.ChatID, featDuelHype) {
		return ""
	}
	if _, isDuel, err := b.st.DuelTargetID(game.ID); err != nil || !isDuel {
		return ""
	}
	belt := b.duelBelt(game.ChatID)
	if belt.LastGameID != game.ID || belt.HolderID == 0 {
		return ""
	}
	names, _ := b.st.PlayerNames(game.ChatID)
	champ := names[belt.HolderID]
	if champ == "" {
		return ""
	}
	switch {
	case belt.ChangedOnLast && belt.PrevHolderID != 0:
		prev := names[belt.PrevHolderID]
		return fmt.Sprintf("\n\n🥋 <b>Новый чемпион дуэлей: %s</b> · пояс переходит от <b>%s</b>",
			esc(champ), esc(prev))
	case belt.ClaimedOnLast:
		return fmt.Sprintf("\n\n🥋 <b>%s</b> забирает первый Пояс дуэлей", esc(champ))
	case belt.DefendedOnLast:
		return fmt.Sprintf("\n\n🥋 <b>%s</b> защищает Пояс дуэлей (защит: %d)", esc(champ), belt.Defenses)
	}
	return ""
}

// postDuelBeltEffects fires on a duel belt change: pings the dethroned champion
// and plays the victory fanfare (if the winner has no custom /phrase audio).
func (b *Bot) postDuelBeltEffects(game *storage.Game, replyTo *tele.Message) {
	if b.tb == nil || !b.featureOn(game.ChatID, featDuelHype) {
		return
	}
	if _, isDuel, err := b.st.DuelTargetID(game.ID); err != nil || !isDuel {
		return
	}
	if evs, err := b.st.GameEvents(game.ChatID, game.ID, evBeltAlert); err == nil && len(evs) > 0 {
		return
	}
	belt := b.duelBelt(game.ChatID)
	if belt.LastGameID != game.ID || !belt.ChangedOnLast || belt.PrevHolderID == 0 || belt.HolderID == 0 {
		return
	}
	champ, err := b.st.PlayerByID(belt.HolderID)
	if err != nil || champ == nil {
		return
	}
	prev, err := b.st.PlayerByID(belt.PrevHolderID)
	if err != nil || prev == nil {
		return
	}
	opts := &tele.SendOptions{
		ParseMode:             tele.ModeHTML,
		DisableWebPagePreview: true,
		AllowWithoutReply:     true,
	}
	if replyTo != nil && replyTo.ID != 0 {
		opts.ReplyTo = replyTo
	}
	text := fmt.Sprintf("🥋 <b>Пояс дуэлей сменил владельца</b>\n<b>%s</b> забирает пояс у %s.",
		esc(champ.Name), mention(*prev))
	if _, err := b.tb.Send(tele.ChatID(game.ChatID), text, opts); err != nil {
		log.Printf("postDuelBeltEffects.alert %d: %v", game.ID, err)
		return
	}
	b.logEvent(storage.Event{ChatID: game.ChatID, GameID: game.ID, Kind: evBeltAlert})

	// Play built-in fanfare silently unless the winner already has a custom /phrase audio.
	if ref, _ := b.st.PhraseAudio(champ.ID); ref != "" {
		return
	}
	b.sendDuelFanfare(game.ChatID, champ.Name, replyTo)
}

func (b *Bot) sendDuelFanfare(chatID int64, champName string, replyTo *tele.Message) {
	if b.tb == nil || len(duelFanfareM4A) == 0 {
		return
	}
	audio := &tele.Audio{
		File:      tele.FromReader(bytes.NewReader(duelFanfareM4A)),
		FileName:  "duel_fanfare.m4a",
		Title:     "🥋 Чемпион дуэлей · " + champName,
		Performer: "Sudoku League",
		Duration:  2,
	}
	opts := &tele.SendOptions{DisableNotification: true, AllowWithoutReply: true}
	if replyTo != nil && replyTo.ID != 0 {
		opts.ReplyTo = replyTo
	}
	if _, err := b.tb.Send(tele.ChatID(chatID), audio, opts); err != nil {
		log.Printf("sendDuelFanfare %d: %v", chatID, err)
	}
}

// postDuelPoster renders and sends a silent UFC-style fight poster PNG as a
// reply to a newly issued duel challenge.
func (b *Bot) postDuelPoster(chatID int64, caller, target *storage.Player, difficulty string, bestOf int, code string, ratC, ratT, gainC, gainT int, replyTo *tele.Message) {
	if b.tb == nil || !b.featureOn(chatID, featDuelHype) || caller == nil || target == nil {
		return
	}
	belt := b.duelBelt(chatID)
	titleFight := isBeltFight(belt, caller.ID, target.ID)
	beltNote := ""
	if titleFight {
		switch {
		case belt.HolderID == 0:
			beltNote = "БОЙ ЗА ПЕРВЫЙ ПОЯС"
		case belt.Defenses > 0:
			beltNote = fmt.Sprintf("БОЙ ЗА ПОЯС · ЗАЩИТ: %d", belt.Defenses)
		default:
			beltNote = "БОЙ ЗА ПОЯС ДУЭЛЕЙ"
		}
	}

	title := "ДУЭЛЬ · " + strings.ToUpper(titleCase(difficulty))
	if bestOf > 1 {
		title = fmt.Sprintf("СЕРИЯ BO%d · %s", bestOf, strings.ToUpper(titleCase(difficulty)))
	}

	var winsA, winsB int
	var streak string
	if hist, err := b.st.PairHistory(chatID, caller.ID, target.ID); err == nil && len(hist) > 0 {
		winsA, winsB = countPairWins(hist, caller.ID)
		if winID, n := headPairStreak(hist); n >= 2 {
			who := target.Name
			if winID == caller.ID {
				who = caller.Name
			}
			streak = fmt.Sprintf("последние %d за %s", n, who)
		}
	}

	card := chart.DuelCard{
		Title:      title,
		TitleFight: titleFight,
		BeltNote:   beltNote,
		A: chart.DuelFighter{
			Name:    caller.Name,
			Rating:  ratC,
			Gain:    gainC,
			Loss:    gainT,
			HasBelt: belt.HolderID == caller.ID,
		},
		B: chart.DuelFighter{
			Name:    target.Name,
			Rating:  ratT,
			Gain:    gainT,
			Loss:    gainC,
			HasBelt: belt.HolderID == target.ID,
		},
		WinsA:  winsA,
		WinsB:  winsB,
		Streak: streak,
		Code:   code,
	}
	pngBytes, err := chart.RenderDuelCard(card)
	if err != nil {
		log.Printf("postDuelPoster.render: %v", err)
		return
	}
	photo := &tele.Photo{File: tele.FromReader(bytes.NewReader(pngBytes))}
	opts := &tele.SendOptions{DisableNotification: true, AllowWithoutReply: true}
	if replyTo != nil && replyTo.ID != 0 {
		opts.ReplyTo = replyTo
	}
	if _, err := b.tb.Send(tele.ChatID(chatID), photo, opts); err != nil {
		log.Printf("postDuelPoster.send: %v", err)
	}
}

// postDuelGong plays the chat's custom duel sound (/duel audio) or the built-in
// boxing ring bell silently when a duel challenge is accepted.
func (b *Bot) postDuelGong(chatID int64, nameA, nameB string, replyTo *tele.Message) {
	if b.tb == nil || !b.featureOn(chatID, featDuelHype) {
		return
	}
	opts := &tele.SendOptions{DisableNotification: true, AllowWithoutReply: true}
	if replyTo != nil && replyTo.ID != 0 {
		opts.ReplyTo = replyTo
	}
	if ref, err := b.st.State(duelAudioStateKey(chatID)); err == nil && ref != "" {
		if media := phraseAudioSendable(ref); media != nil {
			if _, err := b.tb.Send(tele.ChatID(chatID), media, opts); err != nil {
				log.Printf("postDuelGong.custom %d: %v", chatID, err)
			}
			return
		}
	}
	if len(duelGongM4A) == 0 {
		return
	}
	title := "⚔️ Гонг дуэли"
	if nameA != "" && nameB != "" {
		title = fmt.Sprintf("⚔️ %s vs %s", nameA, nameB)
	}
	audio := &tele.Audio{
		File:      tele.FromReader(bytes.NewReader(duelGongM4A)),
		FileName:  "duel_gong.m4a",
		Title:     title,
		Performer: "Гонг дуэли · Sudoku League",
		Duration:  2,
	}
	if _, err := b.tb.Send(tele.ChatID(chatID), audio, opts); err != nil {
		log.Printf("postDuelGong.builtin %d: %v", chatID, err)
	}
}

// isDuelAudioCaption reports whether a media caption is "/duel audio" or "/duel sound".
func isDuelAudioCaption(caption string) bool {
	fields := strings.Fields(strings.TrimSpace(caption))
	if len(fields) < 2 {
		return false
	}
	cmd := strings.ToLower(fields[0])
	if i := strings.IndexByte(cmd, '@'); i >= 0 {
		cmd = cmd[:i]
	}
	if cmd != "/duel" {
		return false
	}
	sub := strings.ToLower(fields[1])
	return sub == "audio" || sub == "sound" || sub == "звук"
}

// setDuelAudio handles "/duel audio" (reply or caption on mp3/voice) and
// "/duel audio сброс" to restore the built-in boxing bell.
func (b *Bot) setDuelAudio(c tele.Context, args []string) error {
	chatID := c.Chat().ID
	clear := false
	if len(args) >= 2 {
		switch strings.ToLower(args[1]) {
		case "off", "clear", "reset", "сброс", "убрать", "удалить", "-":
			clear = true
		}
	}
	key := duelAudioStateKey(chatID)
	if clear {
		if err := b.st.SetState(key, ""); err != nil {
			return b.fail(c, "duelAudio.clear", err)
		}
		return b.quiet(c, "🔔 Кастомный звук дуэли сброшен: снова играет встроенный гонг.")
	}
	ref := phraseAudioFile(c.Message())
	if ref == "" {
		cur, _ := b.st.State(key)
		status := "сейчас играет встроенный боксёрский гонг."
		if cur != "" {
			status = "сейчас задан свой звук чата."
		}
		return b.ephemeral(c,
			"🔔 <b>Звук дуэли</b> ("+status+")\n"+
				"Ответь <code>/duel audio</code> на mp3 или голосовое (или пришли с такой подписью) · он заиграет при принятии дуэли.\n"+
				"<code>/duel audio сброс</code> · вернуть встроенный гонг")
	}
	if err := b.st.SetState(key, ref); err != nil {
		return b.fail(c, "duelAudio.set", err)
	}
	return b.quiet(c, "🔔 Звук дуэли сохранён: теперь он будет звучать при старте каждой дуэли.")
}

// onAudioOrVoice dispatches uploaded audio/voice files with captions to either
// /duel audio or /phrase audio.
func (b *Bot) onAudioOrVoice(c tele.Context) error {
	if m := c.Message(); m != nil && audioRef(m) != "" && isDuelAudioCaption(m.Caption) {
		if _, err := b.ensure(c); err != nil {
			return b.fail(c, "onDuelAudio.ensure", err)
		}
		return b.setDuelAudio(c, []string{"audio"})
	}
	return b.onPhraseAudio(c)
}

// quickDuelButton offers a 1-tap «⚔️ 1v1» button directly under a close seasonal
// game (1st and 2nd place separated by <= duelQuickMaxGapSecs, or a 2-player game).
func (b *Bot) quickDuelButton(game *storage.Game) (tele.Btn, bool) {
	if !b.featureOn(game.ChatID, featDuelHype) {
		return tele.Btn{}, false
	}
	rows, err := b.st.GameResults(game.ID)
	if err != nil || len(rows) < 2 || rows[0].Rank != 1 || rows[1].Rank != 2 {
		return tele.Btn{}, false
	}
	closeFinish := rows[0].Duration > 0 && rows[1].Duration > 0 &&
		rows[1].Duration-rows[0].Duration >= 0 && rows[1].Duration-rows[0].Duration <= duelQuickMaxGapSecs
	if !closeFinish && len(rows) != 2 {
		return tele.Btn{}, false
	}
	diff := game.Difficulty.String
	if !validDifficulty[diff] {
		diff = "medium"
	}
	m := &tele.ReplyMarkup{}
	label := fmt.Sprintf("⚔️ 1v1: %s vs %s", clipRunes(rows[0].Name, 8), clipRunes(rows[1].Name, 8))
	payload := fmt.Sprintf("%s:%d:%d", diff, rows[0].PlayerID, rows[1].PlayerID)
	return m.Data(label, cbQuickDuel, payload), true
}

// onQuickDuel turns a 1-tap «⚔️ 1v1» button press under a seasonal result into
// an immediate 1-game duel challenge between those two players.
func (b *Bot) onQuickDuel(c tele.Context) error {
	parts := strings.Split(c.Data(), ":")
	if len(parts) != 3 {
		return c.Respond(&tele.CallbackResponse{Text: "Не понял выбор"})
	}
	diff := parts[0]
	if !validDifficulty[diff] {
		diff = "medium"
	}
	p1, err1 := strconv.ParseInt(parts[1], 10, 64)
	p2, err2 := strconv.ParseInt(parts[2], 10, 64)
	if err1 != nil || err2 != nil || p1 == 0 || p2 == 0 {
		return c.Respond(&tele.CallbackResponse{Text: "Не понял выбор"})
	}
	me := realSender(c)
	if me == nil {
		return c.Respond(&tele.CallbackResponse{Text: "Не вижу кто ты"})
	}
	caller, err := b.st.PlayerByTg(c.Chat().ID, me.ID)
	if err != nil {
		return b.fail(c, "onQuickDuel.caller", err)
	}
	if caller == nil || (caller.ID != p1 && caller.ID != p2) {
		return c.Respond(&tele.CallbackResponse{Text: "Эту кнопку жмёт один из двоих участников"})
	}
	targetID := p1
	if caller.ID == p1 {
		targetID = p2
	}
	target, err := b.st.PlayerByID(targetID)
	if err != nil {
		return b.fail(c, "onQuickDuel.target", err)
	}
	if target == nil {
		return c.Respond(&tele.CallbackResponse{Text: "Игрок не найден"})
	}
	_, err = b.issueDuel(c, caller, target, diff, 1, placeNew)
	return err
}

// duelPickKeyboardEnriched decorates opponent buttons with all-time H2H score
// and the belt badge (🥋), plus a back button to /play.
func (b *Bot) duelPickKeyboardEnriched(chatID, callerID int64, difficulty string, others []storage.Player, ownerTg int64, bestOf int) *tele.ReplyMarkup {
	if !b.featureOn(chatID, featDuelHype) {
		return duelPickKeyboardBo(difficulty, others, ownerTg, bestOf)
	}
	belt := b.duelBelt(chatID)
	m := &tele.ReplyMarkup{}
	var btns []tele.Btn
	for _, p := range others {
		label := "⚔️ " + clipRunes(p.Name, 14)
		if hist, err := b.st.PairHistory(chatID, callerID, p.ID); err == nil && len(hist) > 0 {
			wA, wB := countPairWins(hist, callerID)
			label += fmt.Sprintf(" (%d:%d)", wA, wB)
		}
		if belt.HolderID == p.ID {
			label += " 🥋"
		}
		data := fmt.Sprintf("%s:%d:%d", difficulty, p.ID, ownerTg)
		if bestOf > 0 {
			data += fmt.Sprintf(":%d", bestOf)
		}
		btns = append(btns, m.Data(label, cbDuelPick, data))
	}
	var rows []tele.Row
	for _, btn := range btns {
		rows = append(rows, m.Row(btn))
	}
	rows = append(rows, m.Row(
		m.Data("⬅️ Назад", cbPlayBack),
		m.Data("✖️ Отмена", cbDuelCancel, strconv.FormatInt(ownerTg, 10)),
	))
	m.Inline(rows...)
	return m
}

// duelDroughtLine nudges the chat in the evening when no duel has been played
// for >= duelDroughtDays, referencing the Lineal Duel Belt.
func (b *Bot) duelDroughtLine(chatID int64, now time.Time) string {
	if !b.featureOn(chatID, featDuelHype) {
		return ""
	}
	players, err := b.st.ListPlayers(chatID)
	if err != nil || len(players) < 2 {
		return ""
	}
	recent, err := b.st.RecentDuels(chatID, 1)
	if err != nil {
		return ""
	}
	if len(recent) == 0 {
		// Only nudge a chat that already plays regular games (at least 5).
		if total, err := b.st.TotalGames(chatID); err != nil || total < 5 {
			return ""
		}
		return "⚔️ Ни одной дуэли в истории чата · 🥋 первый Пояс дуэлей ещё свободен (/duel)"
	}
	lastAt, err := parseDBTime(recent[0].CompletedAt)
	if err != nil {
		return ""
	}
	days := int(now.UTC().Sub(lastAt) / (24 * time.Hour))
	if days < duelDroughtDays {
		return ""
	}
	belt := b.duelBelt(chatID)
	if belt.HolderID != 0 {
		if names, err := b.st.PlayerNames(chatID); err == nil && names[belt.HolderID] != "" {
			return fmt.Sprintf("⚔️ Без дуэлей уже %d %s · 🥋 пояс у <b>%s</b> ждёт претендента (/duel)",
				days, plural(days, "день", "дня", "дней"), esc(names[belt.HolderID]))
		}
	}
	return fmt.Sprintf("⚔️ Без дуэлей уже %d %s · пора вызвать соперника на 1v1 (/duel)",
		days, plural(days, "день", "дня", "дней"))
}
