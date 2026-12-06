package bot

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
	"github.com/joerude/sudoku-bot-telegram/internal/usdoku"
)

// manualRecordingToast answers «Записать сейчас» while a picker has picks.
const manualRecordingToast = "Идёт ручная запись"

const (
	watchInterval = 25 * time.Second
	// watchWarmInterval polls freshly opened rooms faster for watchWarmWindow
	// so the "everyone joined" notification arrives quickly even if all players
	// click the link right away.
	watchWarmInterval = 10 * time.Second
	watchWarmWindow   = 2 * time.Minute
	// watchHotInterval is used while a round is live (players joined, not all
	// finished) so finish lines land in the chat within seconds.
	watchHotInterval = 7 * time.Second
	watchTimeout     = 3 * time.Hour
	// progressEvery spaces the board fetches behind the card's progress bars:
	// one fetch is a handful of socket.io requests, so not every hot poll.
	progressEvery = 20 * time.Second
)

// resumeWatches restarts pollers for pending games that have a usdoku code,
// so auto-record survives a bot restart.
func (b *Bot) resumeWatches() {
	games, err := b.st.PendingGamesWithCode()
	if err != nil {
		log.Printf("resumeWatches: %v", err)
		return
	}
	for _, g := range games {
		go b.watchGame(g.ID, g.ChatID, g.Code)
	}
	if len(games) > 0 {
		log.Printf("resumed %d usdoku game watch(es)", len(games))
	}
}

// watchGame polls usdoku for a game's result and auto-records it once finished.
// It stops if the game is recorded manually, deleted, or the deadline passes.
// While the round is live it polls faster and mirrors each finish into the
// game's chat post (liveUpdate).
func (b *Bot) watchGame(gameID, chatID int64, code string) {
	defer dropLive(gameID)
	markWatching(gameID)
	defer unmarkWatching(gameID)
	defer setRoomBusy(gameID, false)
	defer dropReplay(gameID)
	defer dropPulse(gameID)
	watchStart := time.Now()
	deadline := watchStart.Add(watchTimeout)
	var state watchState
	var status string // usdoku status at the previous successful poll
	var prog *usdoku.Progress
	var progAt time.Time
	for {
		g, err := b.st.GameByID(gameID)
		if err != nil {
			log.Printf("watchGame.game %s: %v", code, err)
			return
		}
		if g == nil || g.Status != "pending" || g.Deleted {
			return
		}

		interval := watchInterval
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		info, err := b.ud.Info(ctx, code)
		cancel()
		if err != nil {
			log.Printf("watchGame.info %s: %v", code, err)
		} else {
			b.duelRoomSeen(g, info)
			if roundStarted(status, info.Info.Status) {
				go b.postBoard(g)
			}
			status = info.Info.Status
			settled := state.shouldRecord(time.Now(), len(info.FinishOrder()), len(info.Players), info.Finished(),
				prog.Cells())
			if settled || b.duelDecided(g, info) {
				if b.autoRecord(g, info) {
					return
				}
				// A manual recording is open: leave it alone and look again, the
				// picks may be cleared or the game closed by hand.
			}
			if racing(info) && time.Since(progAt) >= progressEvery {
				progAt = time.Now()
				if p, err := b.fetchProgress(code); err != nil {
					log.Printf("watchGame.progress %s: %v", code, err)
				} else {
					prog = &p
					addReplaySample(gameID, p, progAt) // feeds «Ход игры» after the record
				}
			}
			b.liveUpdate(gameID, info, prog) // dedupes: edits only when the card text changes
			if len(info.Players) > 0 && !info.Finished() {
				interval = watchHotInterval
			} else if time.Since(watchStart) < watchWarmWindow {
				interval = watchWarmInterval
			}
		}

		if time.Now().After(deadline) {
			log.Printf("watchGame %s: gave up after %s", code, watchTimeout)
			return
		}
		time.Sleep(interval)
	}
}

// duelDecided reports whether one of the two duelists has finished: a duel has
// one winner, so there is nobody left to wait for (the other one is the loser
// either way, and latefinish still tells the chat if they solve it later).
func (b *Bot) duelDecided(g *storage.Game, info *usdoku.GameInfo) bool {
	order := info.FinishOrder()
	if len(order) == 0 {
		return false
	}
	pair, err := b.st.DuelPlayerIDs(g.ID)
	if err != nil {
		log.Printf("duelDecided.pair: %v", err)
		return false
	}
	nicks := make([]string, len(order))
	for i, p := range order {
		nicks[i] = p.Name
	}
	return duelistFinished(nicks, pair, func(nick string) int64 {
		pl, _ := b.st.PlayerByNick(g.ChatID, nick)
		if pl == nil {
			return 0
		}
		return pl.ID
	})
}

// duelistFinished reports whether any finisher is one of the duel pair; a
// guest finishing in a duel room does not decide anything.
func duelistFinished(finishers []string, pair []int64, idOf func(nick string) int64) bool {
	if len(pair) != 2 {
		return false
	}
	for _, nick := range finishers {
		if id := idOf(nick); id != 0 && (id == pair[0] || id == pair[1]) {
			return true
		}
	}
	return false
}

// racing reports whether a round is under way with somebody still solving:
// the only time the card's progress bars mean anything. It holds through the
// drain after the first finish, when usdoku already calls the game over.
func racing(info *usdoku.GameInfo) bool {
	if info.Info.StartedAt <= 0 {
		return false // lobby
	}
	for _, p := range info.Players {
		if p.CompletedAt == nil {
			return true
		}
	}
	return false
}

// fetchProgress reads the room's board progress.
func (b *Bot) fetchProgress(code string) (usdoku.Progress, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return b.ud.Progress(ctx, code)
}

// autoRecord maps usdoku players (by nickname) to registered players and records
// the finish order. It records only when the field was genuinely contested: at
// least two known players joined and every joined nick is recognised. A
// did-not-finish is fine — that player simply isn't in the finish order and
// scores 0. Otherwise it asks for a manual entry instead of guessing.
//
// Returns false only when it did nothing because somebody is recording the game
// by hand (picks already exist): the usdoku order must not be appended onto
// theirs, and a fallback note would overwrite their picker.
func (b *Bot) autoRecord(game *storage.Game, info *usdoku.GameInfo) (handled bool) {
	to := tele.ChatID(game.ChatID)

	// The watcher and a «Записать сейчас» tap can both get here: one at a time,
	// and the loser finds the game already closed.
	defer recordingGames.Lock(game.ID)()
	if cur, err := b.st.GameByID(game.ID); err != nil || cur == nil || cur.Status != "pending" || cur.Deleted {
		return true
	}
	// Picks already made (by hand, or usdoku's finishers the picker locked in)
	// stop the auto-record unless they are the head of usdoku's order: then it
	// only appends the rest.
	picked, err := b.st.PickedPlayerIDs(game.ID)
	if err != nil {
		log.Printf("autoRecord.results: %v", err)
		return true
	}
	manualSkip := func() bool {
		log.Printf("🤖 game %d: manual recording in progress, auto-record skipped", game.ID)
		return false
	}

	// A duel counts only its two participants — anyone else in the room is a
	// guest and must not end up in the duel's results (that skews every duel
	// stat and misnames the loser in the recent-duels log).
	pair, err := b.st.DuelPlayerIDs(game.ID)
	if err != nil {
		log.Printf("autoRecord.pair: %v", err)
	}
	isDuel := len(pair) == 2
	inPair := make(map[int64]bool, len(pair))
	for _, id := range pair {
		inPair[id] = true
	}

	// Map everyone who joined; collect unknown nicks and known player ids.
	mappedJoined := 0
	var unknown []string
	var joinedIDs []int64
	for _, p := range info.Players {
		pl, err := b.st.PlayerByNick(game.ChatID, p.Name)
		if err != nil {
			log.Printf("autoRecord.nick: %v", err)
		}
		if isDuel && (pl == nil || !inPair[pl.ID]) {
			continue // guest in a duel room — ignored, doesn't block auto-record
		}
		if pl != nil {
			mappedJoined++
			joinedIDs = append(joinedIDs, pl.ID)
		} else {
			unknown = append(unknown, p.Name)
		}
	}

	// Finishers in order; map the known ones to player ids, keeping solve times.
	type pick struct {
		id, durSecs int64
	}
	var picks []pick
	var finisherNicks []string
	for _, p := range info.FinishOrder() {
		finisherNicks = append(finisherNicks, p.Name)
		pl, _ := b.st.PlayerByNick(game.ChatID, p.Name)
		if pl == nil || (isDuel && !inPair[pl.ID]) {
			continue
		}
		secs := p.SolveSeconds(info.Info.StartedAt)
		if secs == 0 {
			var comp int64
			if p.CompletedAt != nil {
				comp = *p.CompletedAt
			}
			log.Printf("⏱ no solve time for %s: startedAt=%d joinedAt=%d completedAt=%d",
				p.Name, info.Info.StartedAt, p.JoinedAt, comp)
		}
		picks = append(picks, pick{id: pl.ID, durSecs: secs})
	}

	// fallback is set when a human has to decide; with picks already made it
	// is not shown either (it would overwrite their picker).
	var fallback func()
	if isDuel {
		// Both duelists must be in the room (matched by nick) and at least
		// one must finish; otherwise a human decides.
		if mappedJoined < 2 || len(picks) == 0 {
			fallback = func() {
				log.Printf("🤖 duel %d → manual: mappedJoined=%d picks=%d finishers=%v",
					game.ID, mappedJoined, len(picks), finisherNicks)
				b.fallbackNote(game, "⚔️ Не смог авто-записать дуэль, запишите результат вручную:",
					recordKeyboard(game.ID))
			}
		}
	} else {
		min := b.minPlayers(game.ChatID)

		switch {
		case len(unknown) == 0 && mappedJoined < min:
			// Too few known players actually joined: don't count it (anti-farming).
			fallback = func() {
				log.Printf("🤖 game %d not counted: mappedJoined=%d < min=%d", game.ID, mappedJoined, min)
				b.fallbackNote(game, notCountedText(min), notCountedKeyboard(game.ID))
			}
		case len(unknown) > 0 || len(picks) == 0:
			fallback = func() {
				log.Printf("🤖 game %d finished, finishers=%v unknown=%v mappedJoined=%d → manual",
					game.ID, finisherNicks, unknown, mappedJoined)
				b.fallbackNote(game, autoMappingText(finisherNicks, unknown),
					recordAndClaimKeyboard(game.ID, unknown))
			}
		}
	}
	pickIDs := make([]int64, len(picks))
	for i, pk := range picks {
		pickIDs[i] = pk.id
	}
	switch {
	case len(picked) > 0 && (fallback != nil || !isPrefix(picked, pickIDs)):
		return manualSkip()
	case fallback != nil:
		fallback()
		return true
	}
	log.Printf("🤖 game %d auto-recording, order=%v", game.ID, finisherNicks)

	for i, pk := range picks {
		if i < len(picked) { // already placed, in usdoku's order: just add the time
			if pk.durSecs > 0 {
				if err := b.st.SetPickDuration(game.ID, pk.id, pk.durSecs); err != nil {
					log.Printf("autoRecord.duration: %v", err)
				}
			}
			continue
		}
		if err := b.st.AddPickTimed(game.ID, pk.id, pk.durSecs); err != nil {
			log.Printf("autoRecord.pick: %v", err)
		}
	}
	finished := make(map[int64]bool, len(picks))
	for _, pk := range picks {
		finished[pk.id] = true
	}
	for _, id := range joinedIDs {
		if !finished[id] {
			if err := b.st.AddDNF(game.ID, id); err != nil {
				log.Printf("autoRecord.dnf: %v", err)
			}
		}
	}
	b.logDNFProgress(game, info)
	result, seasonEnd, err := b.scoreAndCheck(game)
	if errors.Is(err, storage.ErrGameNotPending) {
		log.Printf("🤖 game %d already closed, skipping auto-post", game.ID)
		return true
	}
	if err != nil {
		log.Printf("autoRecord.score: %v", err)
		b.fallbackNote(game, "⚠️ Не удалось авто-записать результат. Запишите вручную:",
			recordKeyboard(game.ID))
		return true
	}
	lateWatchArm(game.ID) // watchLateFinish below takes over and clears it
	b.logRaceDrama(game, info)
	result += b.resultFooters(game)
	// The result is a NEW message (an edit would not notify anyone); the card
	// is retired to a one-liner pointing at it.
	posted, err := b.tb.Send(to, autoResultHeader()+result, b.resultKB(game.ID))
	if err != nil {
		log.Printf("autoRecord.send: %v", err)
		posted = nil
	}
	b.closeCard(game.ID)
	b.cleanupPulse(game.ChatID, game.ID)
	b.postWinnerMedia(game, posted)
	b.postHistoryMilestones(game, posted)
	b.postDuelBeltEffects(game, posted)
	b.reactToResult(game, posted)
	go b.postReplay(game, info, posted, takeReplay(game.ID))
	go b.watchLateFinish(game, info, posted)
	if seasonEnd != "" {
		_, _ = b.tb.Send(to, seasonEnd)
		b.postSeasonPoster(game.ChatID, game.SeasonID)
	}
	return true
}

// isPrefix reports whether head is the start of full.
func isPrefix(head, full []int64) bool {
	if len(head) > len(full) {
		return false
	}
	for i := range head {
		if head[i] != full[i] {
			return false
		}
	}
	return true
}

// fallbackNote turns the game's card into a manual-entry prompt after a failed
// auto-record. The game is marked reminded: the prompt IS the nudge, and the
// stale-game reminder would otherwise rewrite it and wipe its claim buttons.
func (b *Bot) fallbackNote(game *storage.Game, text string, kb *tele.ReplyMarkup) {
	b.cardNote(game.ID, game.ChatID, text, kb)
	if err := b.st.MarkReminded(game.ID); err != nil {
		log.Printf("fallbackNote.mark %d: %v", game.ID, err)
	}
}

// onClaimNick binds an unrecognised usdoku nick to the tapping player, so future
// games auto-record for them. The claim button then disappears from the post and,
// once every nick in the room is known, the game is recorded right away.
func (b *Bot) onClaimNick(c tele.Context) error {
	data := c.Data()
	i := strings.IndexByte(data, ':')
	if i < 0 {
		return c.Respond(&tele.CallbackResponse{Text: "Не понял ник"})
	}
	gameID, nick := parseID(data[:i]), data[i+1:]
	sender := realSender(c)
	if sender == nil {
		return c.Respond(&tele.CallbackResponse{Text: "Не получилось определить тебя"})
	}
	player, err := b.st.PlayerByTg(c.Chat().ID, sender.ID)
	if err != nil {
		return b.fail(c, "onClaimNick.player", err)
	}
	if player == nil {
		return c.Respond(&tele.CallbackResponse{Text: guardJoinFirst})
	}
	claimed, err := b.st.ClaimNick(player.ID, nick)
	if err != nil {
		return b.fail(c, "onClaimNick.set", err)
	}
	if !claimed {
		text := "Ник " + nick + " уже занят"
		if owner, _ := b.st.PlayerByNick(c.Chat().ID, nick); owner != nil {
			text += ": " + owner.Name
		}
		return c.Respond(&tele.CallbackResponse{Text: text})
	}
	_ = c.Respond(&tele.CallbackResponse{Text: "Готово: ник " + nick + " привязан"})
	b.afterClaim(c, gameID)
	return nil
}

// afterClaim refreshes the fallback post after a claim: drop the claimed nick's
// button, or, when no unknown nick is left, record the game from fresh state.
func (b *Bot) afterClaim(c tele.Context, gameID int64) {
	game, err := b.st.GameByID(gameID)
	if err != nil || game == nil || game.Status != "pending" || game.Deleted ||
		!game.UsdokuCode.Valid || game.UsdokuCode.String == "" {
		return
	}
	if manual, err := b.st.HasResults(gameID); err != nil || manual {
		return // recorded by hand right now: the pressed message is their picker
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	info, err := b.ud.Info(ctx, game.UsdokuCode.String)
	if err != nil {
		log.Printf("afterClaim.info %s: %v", game.UsdokuCode.String, err)
		return
	}
	unknown := b.unknownNicks(game.ChatID, info)
	if len(unknown) == 0 {
		b.autoRecord(game, info)
		return
	}
	if err := c.Edit(autoMappingText(finisherNicks(info), unknown),
		recordAndClaimKeyboard(gameID, unknown)); err != nil {
		log.Printf("afterClaim.edit: %v", err)
	}
}

// unknownNicks lists the room's usdoku nicks that match no registered player.
func (b *Bot) unknownNicks(chatID int64, info *usdoku.GameInfo) []string {
	var unknown []string
	for _, p := range info.Players {
		if pl, err := b.st.PlayerByNick(chatID, p.Name); err == nil && pl == nil {
			unknown = append(unknown, p.Name)
		}
	}
	return unknown
}

// finisherNicks is the room's finish order as usdoku nicks.
func finisherNicks(info *usdoku.GameInfo) []string {
	var nicks []string
	for _, p := range info.FinishOrder() {
		nicks = append(nicks, p.Name)
	}
	return nicks
}

// onRecordNow records the game from a fresh usdoku poll without waiting for the
// drain timer. The watcher notices the game is completed and exits; if it gets
// to autoRecord first, one of the two finds the game closed and does nothing.
func (b *Bot) onRecordNow(c tele.Context) error {
	game, err := b.st.GameByID(parseID(c.Data()))
	if err != nil {
		return b.fail(c, "onRecordNow.game", err)
	}
	if game == nil || game.Status != "pending" || game.Deleted {
		return c.Respond(&tele.CallbackResponse{Text: "Игра уже закрыта"})
	}
	if !game.UsdokuCode.Valid || game.UsdokuCode.String == "" {
		return c.Respond(&tele.CallbackResponse{Text: "У игры нет комнаты usdoku"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second) // the tap is unanswered until Info returns
	defer cancel()
	info, err := b.ud.Info(ctx, game.UsdokuCode.String)
	if err != nil {
		log.Printf("onRecordNow.info %s: %v", game.UsdokuCode.String, err)
		return c.Respond(&tele.CallbackResponse{Text: "usdoku не отвечает, попробуй ещё раз"})
	}
	if len(info.FinishOrder()) == 0 {
		return c.Respond(&tele.CallbackResponse{Text: "Пока никто не финишировал"})
	}
	// autoRecord decides about picks already made: usdoku's own head of the
	// order is extended, a different manual order is left alone.
	if !b.autoRecord(game, info) {
		return c.Respond(&tele.CallbackResponse{Text: manualRecordingToast})
	}
	return c.Respond() // the result, or the manual-entry note, is in the chat now
}
