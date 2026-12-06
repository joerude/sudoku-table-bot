package bot

import (
	"fmt"
	"log"
	"strings"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

// Evening Mini-Tournament / Escalation Ladder (/tourney): 3 seasonal boards in
// a row (Grand Prix 3x Medium, Ladder Easy->Medium->Hard, or Hard Ladder
// Medium->Hard->Extreme). Every board counts as a normal seasonal game while
// the tournament tracks its own evening standings and champion.
const (
	cbTourneyStart = "tstart" // payload: "gp3" | "ladder" | "ladder_hard"
	cbTourneyNext  = "tnext"  // payload: "<tourneyID>"
	cbTourneyStop  = "tstop"  // payload: "<tourneyID>"

	tourneyIdleMinutes = 120
)

type tourneySpec struct {
	Kind   string
	Title  string
	Rounds []string
}

var tourneySpecs = map[string]tourneySpec{
	"gp3":         {Kind: "gp3", Title: "Гран-при", Rounds: []string{"medium", "medium", "medium"}},
	"ladder":      {Kind: "ladder", Title: "Лесенка", Rounds: []string{"easy", "medium", "hard"}},
	"ladder_hard": {Kind: "ladder_hard", Title: "Экстрим-лесенка", Rounds: []string{"medium", "hard", "extreme"}},
}

func tourneyTitle(kind string) string {
	if sp, ok := tourneySpecs[kind]; ok {
		return sp.Title
	}
	return "Мини-турнир"
}

func (b *Bot) onTourney(c tele.Context) error {
	if _, err := b.ensure(c); err != nil {
		return b.fail(c, "onTourney.ensure", err)
	}
	if args := c.Args(); len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "gp3", "gp", "medium":
			return b.startTournament(c, "gp3", placeAuto)
		case "ladder", "лесенка":
			return b.startTournament(c, "ladder", placeAuto)
		case "hard", "extreme", "ladder_hard":
			return b.startTournament(c, "ladder_hard", placeAuto)
		}
	}
	return b.showTourneyPicker(c)
}

func (b *Bot) onPlayTourney(c tele.Context) error {
	_ = c.Respond()
	return b.showTourneyPicker(c)
}

func (b *Bot) showTourneyPicker(c tele.Context) error {
	chatID := c.Chat().ID
	if !b.enoughPlayers(c, chatID) {
		return nil
	}
	if active, err := b.st.ActiveTournament(chatID); err == nil && active != nil {
		done, _ := b.st.TournamentCompletedCount(active.ID)
		stand, _ := b.st.TournamentStandings(active.ID, 0)
		text := tourneyProgressBlock(active, done, stand, false)
		kb := tourneyControlsKeyboard(active, done)
		if c.Callback() != nil && c.Callback().Message != nil {
			return c.Edit(text, kb)
		}
		return c.Send(text, kb)
	}
	text := "🏆 <b>Мини-турнир вечера</b>\nТри сезонные доски подряд с общим зачётом вечера. Выбери формат:"
	kb := tourneyPickerKeyboard()
	if c.Callback() != nil && c.Callback().Message != nil {
		return c.Edit(text, kb)
	}
	return c.Send(text, kb)
}

func tourneyPickerKeyboard() *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	m.Inline(
		m.Row(styled(m.Data("🏆 Гран-при · 3× Medium", cbTourneyStart, "gp3"), styleSuccess)),
		m.Row(m.Data("🔥 Лесенка · Easy → Medium → Hard", cbTourneyStart, "ladder")),
		m.Row(m.Data("💀 Экстрим-лесенка · Medium → Hard → Extreme", cbTourneyStart, "ladder_hard")),
		m.Row(m.Data("⬅️ Назад", cbPlayBack)),
	)
	return m
}

func tourneyControlsKeyboard(tr *storage.Tournament, done int) *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	if done >= len(tr.Rounds) {
		return nil
	}
	nextDiff := titleCase(tr.Rounds[done])
	m.Inline(m.Row(
		styled(m.Data(fmt.Sprintf("▶ Доска %d/%d (%s)", done+1, len(tr.Rounds), nextDiff), cbTourneyNext, gid(tr.ID)), styleSuccess),
		m.Data("✖️ Завершить", cbTourneyStop, gid(tr.ID)),
	))
	return m
}

func (b *Bot) onTourneyStart(c tele.Context) error {
	return b.startTournament(c, c.Data(), placeAuto)
}

func (b *Bot) startTournament(c tele.Context, kind string, place placement) error {
	spec, ok := tourneySpecs[kind]
	if !ok {
		return c.Respond(&tele.CallbackResponse{Text: "Неизвестный формат"})
	}
	if _, err := b.ensure(c); err != nil {
		return b.fail(c, "startTournament.ensure", err)
	}
	chatID := c.Chat().ID
	if !b.enoughPlayers(c, chatID) {
		return nil
	}
	if pending, err := b.st.ActivePendingGame(chatID); err != nil {
		return b.fail(c, "startTournament.pending", err)
	} else if pending != nil {
		return b.pendingConflict(c, pending, "")
	}
	if active, err := b.st.ActiveTournament(chatID); err == nil && active != nil {
		_, _ = b.st.CloseTournament(active.ID, "done")
	}
	tid, err := b.st.CreateTournament(chatID, spec.Kind, spec.Rounds)
	if err != nil {
		return b.fail(c, "startTournament.create", err)
	}
	tr, err := b.st.TournamentByID(tid)
	if err != nil || tr == nil {
		return b.fail(c, "startTournament.load", err)
	}
	return b.launchTourneyBoard(c, tr, 0, place)
}

func (b *Bot) onTourneyNext(c tele.Context) error {
	tr, err := b.st.TournamentByID(parseID(c.Data()))
	if err != nil {
		return b.fail(c, "onTourneyNext.load", err)
	}
	if tr == nil || tr.Status != "active" {
		return c.Respond(&tele.CallbackResponse{Text: "Турнир уже завершён"})
	}
	done, err := b.st.TournamentCompletedCount(tr.ID)
	if err != nil {
		return b.fail(c, "onTourneyNext.done", err)
	}
	if done >= len(tr.Rounds) {
		return c.Respond(&tele.CallbackResponse{Text: "Все доски турнира уже сыграны"})
	}
	return b.launchTourneyBoard(c, tr, done, placeNew)
}

func (b *Bot) onTourneyStop(c tele.Context) error {
	tr, err := b.st.TournamentByID(parseID(c.Data()))
	if err != nil {
		return b.fail(c, "onTourneyStop.load", err)
	}
	if tr == nil || tr.Status != "active" {
		return c.Respond(&tele.CallbackResponse{Text: "Уже завершён"})
	}
	won, err := b.st.CloseTournament(tr.ID, "done")
	if err != nil {
		return b.fail(c, "onTourneyStop.close", err)
	}
	if !won {
		return c.Respond(&tele.CallbackResponse{Text: "Уже завершён"})
	}
	done, _ := b.st.TournamentCompletedCount(tr.ID)
	stand, _ := b.st.TournamentStandings(tr.ID, 0)
	_ = c.Respond(&tele.CallbackResponse{Text: "Турнир завершён"})
	return c.Send(tourneyProgressBlock(tr, done, stand, true))
}

func (b *Bot) launchTourneyBoard(c tele.Context, tr *storage.Tournament, idx int, place placement) error {
	if idx < 0 || idx >= len(tr.Rounds) {
		return nil
	}
	diff := tr.Rounds[idx]
	room, err := b.createGameRoomAt(c, diff, "hardcore", "", place)
	if err != nil {
		return b.fail(c, "launchTourneyBoard.room", err)
	}
	if room == nil {
		if c.Callback() != nil {
			_ = c.Respond()
		}
		return nil
	}
	if err := b.st.SetGameTourney(room.gameID, tr.ID); err != nil {
		log.Printf("launchTourneyBoard.link: %v", err)
	}
	header := fmt.Sprintf("🏆 <b>%s</b> · доска %d/%d\n\n", tourneyTitle(tr.Kind), idx+1, len(tr.Rounds))
	text := header + b.gameCardText(tr.ChatID, diff, "hardcore", room.code)
	if idx > 0 {
		if players, perr := b.st.ListPlayers(tr.ChatID); perr == nil && len(players) > 0 {
			text += "\n\n" + mentions(players)
		}
	}
	return b.publishCard(room, tr.ChatID, "", text, recordKeyboard(room.gameID))
}

// tourneyFooter renders the evening tournament standings under a completed board
// and declares the champion on the final board.
func (b *Bot) tourneyFooter(game *storage.Game) string {
	tr, err := b.st.TournamentOfGame(game.ID)
	if err != nil || tr == nil {
		return ""
	}
	tr, done, _, err := b.st.SettleTournament(tr.ID)
	if err != nil {
		log.Printf("tourneyFooter.settle: %v", err)
		return ""
	}
	boardNo, err := b.st.TournamentBoardNumber(tr.ID, game.ID)
	if err != nil || boardNo == 0 {
		boardNo = done
	}
	stand, err := b.st.TournamentStandings(tr.ID, game.ID)
	if err != nil {
		log.Printf("tourneyFooter.standings: %v", err)
		return ""
	}
	finished := tr.Status == "done" && boardNo >= len(tr.Rounds)
	return "\n\n" + tourneyProgressBlock(tr, boardNo, stand, finished)
}

func tourneyProgressBlock(tr *storage.Tournament, boardNo int, stand []storage.TourneyStanding, finished bool) string {
	var b strings.Builder
	title := tourneyTitle(tr.Kind)
	if finished {
		fmt.Fprintf(&b, "🏆 <b>%s · итог</b> (%d/%d)\n", title, boardNo, len(tr.Rounds))
	} else {
		fmt.Fprintf(&b, "🏆 <b>%s</b> · доска %d/%d\n", title, boardNo, len(tr.Rounds))
	}
	if len(stand) == 0 {
		return strings.TrimRight(b.String(), "\n")
	}
	cells := make([][]string, len(stand))
	for i, s := range stand {
		cells[i] = []string{
			clipRunes(s.Name, raceNameMax),
			fmt.Sprintf("%d %s", s.Points, pointsWord(s.Points)),
			fmt.Sprintf("%d поб", s.Wins),
		}
	}
	al := alignRows(cells, 1, 2)
	for i := range stand {
		b.WriteString(medal(i+1) + " " + codeRow(al[i]) + "\n")
	}
	if finished && stand[0].Points > 0 {
		fmt.Fprintf(&b, "👑 Победитель вечера: <b>%s</b>", esc(stand[0].Name))
	}
	return strings.TrimRight(b.String(), "\n")
}

// tourneyResultKB replaces plain «Ещё одну» with the next tournament board CTA
// while the tournament is active.
func (b *Bot) tourneyResultKB(gameID int64) *tele.ReplyMarkup {
	tr, err := b.st.TournamentOfGame(gameID)
	if err != nil || tr == nil || tr.Status != "active" {
		return nil
	}
	done, err := b.st.TournamentCompletedCount(tr.ID)
	if err != nil || done >= len(tr.Rounds) {
		return nil
	}
	m := &tele.ReplyMarkup{}
	nextDiff := titleCase(tr.Rounds[done])
	return resultKeyboard(gameID,
		styled(m.Data(fmt.Sprintf("▶ Доска %d/%d (%s)", done+1, len(tr.Rounds), nextDiff), cbTourneyNext, gid(tr.ID)), styleSuccess),
		m.Data("✖️ Завершить", cbTourneyStop, gid(tr.ID)),
	)
}

// abandonStaleTournaments closes idle tournaments quietly via ticker.
func (b *Bot) abandonStaleTournaments() {
	closed, err := b.st.AbandonStaleTournaments(tourneyIdleMinutes)
	if err != nil {
		log.Printf("abandonStaleTournaments: %v", err)
		return
	}
	for i := range closed {
		tr := &closed[i]
		done, _ := b.st.TournamentCompletedCount(tr.ID)
		if done == 0 {
			continue
		}
		stand, _ := b.st.TournamentStandings(tr.ID, 0)
		b.postChat(tr.ChatID, tourneyProgressBlock(tr, done, stand, true), tele.Silent)
	}
}
