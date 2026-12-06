package bot

import (
	"fmt"
	"log"
	"sort"
	"strings"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

// King of the Hill (/koth): rotating 1v1 duels built for a 3+ friend league.
// Winner stays on the throne; loser rotates to the back of the queue and the
// waiting player steps up as the next challenger. Every bout is a real duel
// (Elo and duel records update normally).
const (
	cbKothDiff = "kdiff" // payload: "<difficulty>" or "random"
	cbKothNext = "knext" // payload: "<kothID>"
	cbKothStop = "kstop" // payload: "<kothID>"

	evKothSettled   = "koth_settled"
	kothIdleMinutes = 120
)

func (b *Bot) onKoth(c tele.Context) error {
	if len(c.Args()) > 0 {
		diff, _ := parseNewGameArgs(c.Args())
		return b.startOrShowKoth(c, diff)
	}
	return b.showKothPicker(c)
}

func (b *Bot) onPlayKoth(c tele.Context) error {
	_ = c.Respond()
	return b.showKothPicker(c)
}

func (b *Bot) showKothPicker(c tele.Context) error {
	if _, err := b.ensure(c); err != nil {
		return b.fail(c, "onKoth.ensure", err)
	}
	chatID := c.Chat().ID
	if !b.enoughPlayers(c, chatID) {
		return nil
	}
	if active, err := b.st.ActiveKoth(chatID); err != nil {
		return b.fail(c, "onKoth.active", err)
	} else if active != nil {
		names, _ := b.st.PlayerNames(chatID)
		text := kothStatusText(active, names)
		if c.Callback() != nil && c.Callback().Message != nil {
			return c.Edit(text, kothControlsKeyboard(active.ID))
		}
		return c.Send(text, kothControlsKeyboard(active.ID))
	}
	pending, err := b.st.ActivePendingGame(chatID)
	if err != nil {
		return b.fail(c, "onKoth.pending", err)
	}
	if pending != nil {
		return b.pendingConflict(c, pending, "")
	}
	text := "👑 <b>Царь горы</b>\nДуэли 1v1 на выбывание: победитель держит трон, проигравший уходит в конец очереди. Выбери сложность:"
	kb := kothDiffKeyboard()
	if c.Callback() != nil && c.Callback().Message != nil {
		return c.Edit(text, kb)
	}
	return c.Send(text, kb)
}

func kothDiffKeyboard() *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	m.Inline(
		m.Row(styled(m.Data("🟡 Medium (обычная)", cbKothDiff, "medium"), styleSuccess)),
		m.Row(
			m.Data("🟢 Easy", cbKothDiff, "easy"),
			m.Data("🔴 Hard", cbKothDiff, "hard"),
			m.Data("💀 Extreme", cbKothDiff, "extreme"),
		),
		m.Row(m.Data("🎲 Случайная сложность", cbKothDiff, "random")),
		m.Row(m.Data("⬅️ Назад", cbPlayBack)),
	)
	return m
}

func (b *Bot) onKothDiff(c tele.Context) error {
	diff := c.Data()
	if diff == "random" {
		diff = pickRandomDifficulty()
	} else if !validDifficulty[diff] {
		diff = "medium"
	}
	err := b.startOrShowKoth(c, diff)
	_ = c.Respond()
	return err
}

func (b *Bot) startOrShowKoth(c tele.Context, difficulty string) error {
	if _, err := b.ensure(c); err != nil {
		return b.fail(c, "onKoth.ensure", err)
	}
	chatID := c.Chat().ID
	if !b.enoughPlayers(c, chatID) {
		return nil
	}
	if active, err := b.st.ActiveKoth(chatID); err != nil {
		return b.fail(c, "onKoth.active", err)
	} else if active != nil {
		names, _ := b.st.PlayerNames(chatID)
		text := kothStatusText(active, names)
		if c.Callback() != nil && c.Callback().Message != nil {
			return c.Edit(text, kothControlsKeyboard(active.ID))
		}
		return c.Send(text, kothControlsKeyboard(active.ID))
	}
	pending, err := b.st.ActivePendingGame(chatID)
	if err != nil {
		return b.fail(c, "onKoth.pending", err)
	}
	if pending != nil {
		return b.pendingConflict(c, pending, "")
	}
	me := realSender(c)
	if me == nil {
		return b.ephemeral(c, anonMsg)
	}
	starter, err := b.st.PlayerByTg(chatID, me.ID)
	if err != nil {
		return b.fail(c, "onKoth.starter", err)
	}
	if starter == nil {
		return b.ephemeral(c, guardJoinFirst)
	}
	others, err := b.opponents(chatID, starter.ID)
	if err != nil {
		return b.fail(c, "onKoth.opponents", err)
	}
	if len(others) == 0 {
		return b.ephemeral(c, "Нет соперников. Пусть друзья сделают /setnick.")
	}
	queue := make([]int64, len(others))
	for i, p := range others {
		queue[i] = p.ID
	}
	kothID, err := b.st.CreateKoth(chatID, difficulty, starter.ID, queue)
	if err != nil {
		return b.fail(c, "onKoth.create", err)
	}
	k, err := b.st.KothByID(kothID)
	if err != nil || k == nil {
		return b.fail(c, "onKoth.load", err)
	}
	return b.launchKothBout(c, k, 1, placeAuto)
}

func (b *Bot) onKothNext(c tele.Context) error {
	k, err := b.st.KothByID(parseID(c.Data()))
	if err != nil {
		return b.fail(c, "onKothNext.koth", err)
	}
	if k == nil || k.Status != "active" {
		return c.Respond(&tele.CallbackResponse{Text: "Сессия «Царя горы» уже завершена"})
	}
	games, err := b.st.KothGames(k.ID)
	if err != nil {
		return b.fail(c, "onKothNext.games", err)
	}
	boutNo := 1
	for _, g := range games {
		if g.Status == "completed" {
			boutNo++
		}
	}
	return b.launchKothBout(c, k, boutNo, placeNew)
}

func (b *Bot) onKothStop(c tele.Context) error {
	k, err := b.st.KothByID(parseID(c.Data()))
	if err != nil {
		return b.fail(c, "onKothStop.koth", err)
	}
	if k == nil || k.Status != "active" {
		return c.Respond(&tele.CallbackResponse{Text: "Уже завершено"})
	}
	won, err := b.st.CloseKoth(k.ID)
	if err != nil {
		return b.fail(c, "onKothStop.close", err)
	}
	if !won {
		return c.Respond(&tele.CallbackResponse{Text: "Уже завершено"})
	}
	_ = c.Respond(&tele.CallbackResponse{Text: "Завершено"})
	return c.Send(b.kothSummaryText(k))
}

// launchKothBout creates the next 1v1 duel between the current king and Queue[0].
func (b *Bot) launchKothBout(c tele.Context, k *storage.KothSession, boutNo int, place placement) error {
	if len(k.Queue) == 0 {
		return c.Respond(&tele.CallbackResponse{Text: "В очереди нет претендентов"})
	}
	king, err := b.st.PlayerByID(k.KingID)
	challenger, err2 := b.st.PlayerByID(k.Queue[0])
	if err != nil || err2 != nil || king == nil || challenger == nil {
		return b.fail(c, "launchKothBout.players", fmt.Errorf("missing players %v %v", err, err2))
	}
	var onDeck *storage.Player
	if len(k.Queue) > 1 {
		onDeck, _ = b.st.PlayerByID(k.Queue[1])
	}
	var createdBy int64
	if king.TgID.Valid {
		createdBy = king.TgID.Int64
	} else if u := realSender(c); u != nil {
		createdBy = u.ID
	}
	room, err := b.createGameRoomBy(c, k.Difficulty, "hardcore", "", place, createdBy)
	if err != nil {
		return b.fail(c, "launchKothBout.room", err)
	}
	if room == nil {
		if c.Callback() != nil {
			_ = c.Respond()
		}
		return nil
	}
	if err := b.st.SetDuelTarget(room.gameID, challenger.ID); err != nil {
		return b.fail(c, "launchKothBout.target", err)
	}
	if err := b.st.SetGameKoth(room.gameID, k.ID); err != nil {
		return b.fail(c, "launchKothBout.link", err)
	}
	if _, err := b.st.AcceptDuel(room.gameID); err != nil {
		log.Printf("launchKothBout.accept: %v", err)
	}
	if c.Callback() != nil {
		_ = c.Respond()
	}
	text := kothBoutText(boutNo, k.Difficulty, *king, *challenger, k.Defenses, onDeck, room.code)
	sent, err := b.tb.Send(c.Chat(), text, recordKeyboard(room.gameID))
	if err != nil {
		return b.fail(c, "launchKothBout.send", err)
	}
	b.saveCard(room.gameID, k.ChatID, int64(sent.ID), text, "")
	if room.msg != nil {
		_ = b.tb.Delete(room.msg)
	}
	return nil
}

func kothControlsKeyboard(kothID int64) *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	m.Inline(m.Row(
		styled(m.Data("👑 Следующий бой", cbKothNext, gid(kothID)), styleSuccess),
		m.Data("🏁 Завершить", cbKothStop, gid(kothID)),
	))
	return m
}

func kothBoutText(boutNo int, difficulty string, king, challenger storage.Player, defenses int, onDeck *storage.Player, code string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "👑 <b>Царь горы</b> · бой %d · %s\n", boutNo, titleCase(difficulty))
	if defenses > 0 {
		fmt.Fprintf(&b, "Трон: %s (защит: %d) vs %s\n", mention(king), defenses, mention(challenger))
	} else {
		fmt.Fprintf(&b, "%s vs %s\n", mention(king), mention(challenger))
	}
	if onDeck != nil {
		fmt.Fprintf(&b, "Ждёт очереди: %s\n", esc(onDeck.Name))
	}
	if code != "" {
		fmt.Fprintf(&b, "\nКомната: https://www.usdoku.com/%s", code)
	} else {
		fmt.Fprintf(&b, "\n⚠️ Комнаты на usdoku нет. Создайте вручную (%s) и пришлите <code>/code КОД</code>.", usdokuCreateURL)
	}
	return b.String()
}

func kothStatusText(k *storage.KothSession, names map[int64]string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "👑 <b>Царь горы</b> · %s\n", titleCase(k.Difficulty))
	fmt.Fprintf(&b, "На троне: <b>%s</b> (защит: %d)\n", esc(names[k.KingID]), k.Defenses)
	if len(k.Queue) > 0 {
		q := make([]string, len(k.Queue))
		for i, id := range k.Queue {
			q[i] = esc(names[id])
		}
		fmt.Fprintf(&b, "Очередь: %s", strings.Join(q, " → "))
	}
	return b.String()
}

// kothResult renders a completed King of the Hill bout and advances the throne
// once per game (deduped via evKothSettled).
func (b *Bot) kothResult(game *storage.Game, rows []storage.ResultRow, no duelNo, upset int, phrase string) (string, bool) {
	k, err := b.st.KothOfGame(game.ID)
	if err != nil || k == nil {
		return "", false
	}
	prevKing := k.KingID
	if len(rows) >= 2 && rows[0].Rank == 1 {
		evs, _ := b.st.GameEvents(game.ChatID, game.ID, evKothSettled)
		if len(evs) == 0 {
			if updated, aerr := b.st.AdvanceKoth(k.ID, rows[0].PlayerID, rows[1].PlayerID); aerr == nil && updated != nil {
				k = updated
				b.logEvent(storage.Event{ChatID: game.ChatID, GameID: game.ID, PlayerID: k.KingID, Kind: evKothSettled})
			}
		}
	}
	names, _ := b.st.PlayerNames(game.ChatID)
	return kothResultText(k, prevKing, rows, no, upset, phrase, names), true
}

func kothResultText(k *storage.KothSession, prevKing int64, rows []storage.ResultRow, no duelNo, upset int, phrase string, names map[int64]string) string {
	var b strings.Builder
	b.WriteString("👑 <b>Царь горы</b>\n")
	if no.All > 0 {
		fmt.Fprintf(&b, "Дуэль №%d%s\n", no.All, no.seasonPart())
	}
	if writeDuelGame(&b, rows) {
		if phrase != "" {
			b.WriteString("\n\n" + phraseLine(phrase))
		}
		if upset > 0 {
			fmt.Fprintf(&b, "\n😮 Победа над фаворитом: <b>%s</b> +%d", esc(rows[0].Name), upset)
		}
	}
	b.WriteString("\n\n")
	if k.KingID == prevKing && k.Defenses > 1 {
		fmt.Fprintf(&b, "👑 Трон удержан: <b>%s</b> (защит подряд: %d)", esc(names[k.KingID]), k.Defenses)
	} else {
		fmt.Fprintf(&b, "👑 На троне: <b>%s</b> (защит: %d)", esc(names[k.KingID]), k.Defenses)
	}
	if k.Status == "active" && len(k.Queue) > 0 {
		fmt.Fprintf(&b, "\n⚔️ Следующий бой: <b>%s</b> vs <b>%s</b>", esc(names[k.KingID]), esc(names[k.Queue[0]]))
	}
	return b.String()
}

// kothResultKB attaches «Следующий бой» + «Завершить» to a completed KOTH bout.
func (b *Bot) kothResultKB(gameID int64) *tele.ReplyMarkup {
	k, err := b.st.KothOfGame(gameID)
	if err != nil || k == nil {
		return nil
	}
	if k.Status != "active" {
		return resultKeyboard(gameID)
	}
	m := &tele.ReplyMarkup{}
	return resultKeyboard(gameID,
		styled(m.Data("👑 Следующий бой", cbKothNext, gid(k.ID)), styleSuccess),
		m.Data("🏁 Завершить", cbKothStop, gid(k.ID)),
	)
}

func (b *Bot) kothSummaryText(k *storage.KothSession) string {
	games, _ := b.st.KothGames(k.ID)
	names, _ := b.st.PlayerNames(k.ChatID)
	wins := map[int64]int{}
	bouts := 0
	for _, g := range games {
		if g.Status == "completed" {
			bouts++
			if g.WinnerID > 0 {
				wins[g.WinnerID]++
			}
		}
	}
	var bld strings.Builder
	fmt.Fprintf(&bld, "👑 <b>Итоги «Царя горы»</b> · %s\n", titleCase(k.Difficulty))
	fmt.Fprintf(&bld, "Сыграно боёв: <b>%d</b>\n", bouts)
	if bouts == 0 {
		return strings.TrimRight(bld.String(), "\n")
	}
	if k.BestKingID > 0 && k.BestReign > 0 {
		fmt.Fprintf(&bld, "Лучшая серия на троне: <b>%s</b> (%d %s)\n",
			esc(names[k.BestKingID]), k.BestReign, plural(k.BestReign, "победа", "победы", "побед"))
	}
	type pair struct {
		id int64
		w  int
	}
	var list []pair
	for id, w := range wins {
		list = append(list, pair{id, w})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].w != list[j].w {
			return list[i].w > list[j].w
		}
		return list[i].id < list[j].id
	})
	if len(list) > 0 {
		bld.WriteString("\n")
		cells := make([][]string, len(list))
		for i, p := range list {
			cells[i] = []string{clipRunes(names[p.id], raceNameMax), fmt.Sprintf("%d поб", p.w)}
		}
		al := alignRows(cells, 1)
		for i := range list {
			bld.WriteString(medal(i+1) + " " + codeRow(al[i]) + "\n")
		}
	}
	return strings.TrimRight(bld.String(), "\n")
}

// abandonStaleKoth closes idle King of the Hill sessions quietly via ticker.
func (b *Bot) abandonStaleKoth() {
	closed, err := b.st.AbandonStaleKoth(kothIdleMinutes)
	if err != nil {
		log.Printf("abandonStaleKoth: %v", err)
		return
	}
	for i := range closed {
		k := &closed[i]
		if games, gerr := b.st.KothGames(k.ID); gerr == nil && len(games) > 0 {
			b.postChat(k.ChatID, b.kothSummaryText(k), tele.Silent)
		}
	}
}
