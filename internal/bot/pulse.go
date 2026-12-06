package bot

import (
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/domain"
	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

// featPulse controls the "Live Pulse" layer:
//   - round-start board caption with empty-cell count and chat speed record target;
//   - silent (tele.Silent) in-race banners (first player in lobby, neck-and-neck
//     endgame, first finisher) that auto-delete when the game closes;
//   - silent new-leader banner in /daily;
//   - automatic emoji reactions (setMessageReaction) on notable result posts.
const featPulse = "pulse"

// pulseState tracks which transient silent banners have been sent for one live
// game and their message IDs so cleanupPulse can delete them once the game ends.
type pulseState struct {
	mu              sync.Mutex
	lobbyOpenedSent bool
	closeRaceSent   bool
	firstFinishSent bool
	msgIDs          []int
}

var (
	pulseMu     sync.Mutex
	pulseStates = map[int64]*pulseState{}
)

func getPulse(gameID int64) *pulseState {
	pulseMu.Lock()
	defer pulseMu.Unlock()
	ps := pulseStates[gameID]
	if ps == nil {
		ps = &pulseState{}
		pulseStates[gameID] = ps
	}
	return ps
}

// dropPulse forgets the cached pulse state for a game without deleting its
// messages (used when a watcher exits on timeout).
func dropPulse(gameID int64) {
	pulseMu.Lock()
	delete(pulseStates, gameID)
	pulseMu.Unlock()
}

// cleanupPulse deletes all transient silent live banners posted for gameID and
// clears its state. Best-effort: failures are ignored (bot may lack delete rights
// or the message may already be gone).
func (b *Bot) cleanupPulse(chatID, gameID int64) {
	pulseMu.Lock()
	ps := pulseStates[gameID]
	delete(pulseStates, gameID)
	pulseMu.Unlock()
	if ps == nil || b.tb == nil {
		return
	}
	ps.mu.Lock()
	ids := slices.Clone(ps.msgIDs)
	ps.msgIDs = nil
	ps.mu.Unlock()
	for _, id := range ids {
		if id == 0 {
			continue
		}
		_ = b.tb.Delete(&tele.Message{ID: id, Chat: &tele.Chat{ID: chatID}})
	}
}

// pulseLive sends at most one silent transient banner per live milestone
// (first player in lobby, neck-and-neck endgame, first finisher while others
// still solve) and tracks its message ID for cleanup on game close.
func (b *Bot) pulseLive(game *storage.Game, postMsgID int64, status string, snap liveSnapshot, expectedNames []string) {
	if b.tb == nil || !b.featureOn(game.ChatID, featPulse) {
		return
	}
	ps := getPulse(game.ID)

	// 1. First player entered the room while others are still awaited.
	if status == "pending" && len(snap.Joined) == 1 && len(expectedNames) >= 2 && !lobbyAllJoined(snap.Joined, expectedNames) {
		if text := pulseLobbyOpenedText(snap.Joined[0], expectedNames); text != "" {
			b.sendPulseOnce(game.ChatID, postMsgID, ps, &ps.lobbyOpenedSent, text)
		}
		return
	}

	// 2. Neck-and-neck endgame: nobody finished yet, top 2 are >= 75% / >= 70% and within <= 3 cells.
	if len(snap.Finishers) == 0 && snap.Open > 0 && len(snap.Bars) >= 2 {
		if text := pulseCloseRaceText(snap.Bars, snap.Open); text != "" {
			b.sendPulseOnce(game.ChatID, postMsgID, ps, &ps.closeRaceSent, text)
		}
		return
	}

	// 3. First finisher while at least one player is still solving (skip duels:
	//    a duel auto-records immediately on the first finish).
	if len(snap.Finishers) >= 1 && len(snap.Solving) >= 1 {
		if _, isDuel, err := b.st.DuelTargetID(game.ID); err == nil && !isDuel {
			if text := pulseFirstFinishText(snap); text != "" {
				b.sendPulseOnce(game.ChatID, postMsgID, ps, &ps.firstFinishSent, text)
			}
		}
	}
}

func (b *Bot) sendPulseOnce(chatID, replyMsgID int64, ps *pulseState, flag *bool, text string) {
	ps.mu.Lock()
	if *flag {
		ps.mu.Unlock()
		return
	}
	*flag = true
	ps.mu.Unlock()

	opts := &tele.SendOptions{
		ParseMode:             tele.ModeHTML,
		DisableNotification:   true,
		DisableWebPagePreview: true,
		AllowWithoutReply:     true,
	}
	if replyMsgID != 0 {
		opts.ReplyTo = &tele.Message{ID: int(replyMsgID)}
	}
	sent, err := b.tb.Send(tele.ChatID(chatID), text, opts)
	if err != nil {
		log.Printf("pulseLive.send %d: %v", chatID, err)
		ps.mu.Lock()
		*flag = false
		ps.mu.Unlock()
		return
	}
	if sent != nil && sent.ID != 0 {
		ps.mu.Lock()
		ps.msgIDs = append(ps.msgIDs, sent.ID)
		ps.mu.Unlock()
	}
}

func pulseLobbyOpenedText(first string, expected []string) string {
	var missing []string
	for _, n := range expected {
		if n != first {
			missing = append(missing, n)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("👀 <b>%s</b> уже в комнате · ждём %s", esc(first), escJoin(missing))
}

func pulseCloseRaceText(bars []liveBar, open int) string {
	if open <= 0 || len(bars) < 2 {
		return ""
	}
	top, second := bars[0], bars[1]
	if top.Solved*100 < open*75 || second.Solved*100 < open*70 {
		return ""
	}
	gap := top.Solved - second.Solved
	if gap < 0 || gap > 3 {
		return ""
	}
	if gap == 0 {
		return fmt.Sprintf("🔥 <b>Ноздря в ноздрю:</b> <b>%s</b> и <b>%s</b> идут вровень (%d/%d)",
			esc(top.Name), esc(second.Name), top.Solved, open)
	}
	return fmt.Sprintf("🔥 <b>Ноздря в ноздрю:</b> <b>%s</b> (%d/%d) и <b>%s</b> (%d/%d) · разрыв %d %s",
		esc(top.Name), top.Solved, open, esc(second.Name), second.Solved, open, gap, cellsWord(gap))
}

func pulseFirstFinishText(snap liveSnapshot) string {
	if len(snap.Finishers) == 0 || len(snap.Solving) == 0 {
		return ""
	}
	f := snap.Finishers[0]
	head := fmt.Sprintf("🏁 <b>%s</b> на финише", esc(f.Name))
	if f.Secs > 0 {
		head += fmt.Sprintf(" за <b>%s</b>", fmtDuration(int(f.Secs)))
	}
	var rest string
	if len(snap.Bars) > 0 && snap.Open > 0 {
		parts := make([]string, len(snap.Bars))
		for i, bar := range snap.Bars {
			pct := bar.Solved * 100 / snap.Open
			if pct > 99 {
				pct = 99
			}
			parts[i] = fmt.Sprintf("%s (%d%%)", esc(bar.Name), pct)
		}
		rest = strings.Join(parts, ", ")
	} else {
		rest = escJoin(snap.Solving)
	}
	return head + " · ещё решают: " + rest
}

// dailyLeaderPulseText renders the silent banner when a player sets or beats
// the fastest time of the day in /daily.
func dailyLeaderPulseText(name string, secs int, first bool) string {
	if first {
		return fmt.Sprintf("🎯 <b>Доска дня:</b> <b>%s</b> задаёт планку <b>%s</b> · кто быстрее до 22:00?",
			esc(name), fmtDuration(secs))
	}
	return fmt.Sprintf("🎯 <b>Доска дня:</b> <b>%s</b> выходит в лидеры с <b>%s</b> · кто быстрее до 22:00?",
		esc(name), fmtDuration(secs))
}

// postDailyLeaderPulse sends a silent banner when finisherPlayerID sets a new
// best time on an open /daily challenge.
func (b *Bot) postDailyLeaderPulse(d *storage.DailyChallenge, runs []storage.DailyRun, finisherPlayerID int64, secs int) {
	if b.tb == nil || d == nil || secs <= 0 || !b.featureOn(d.ChatID, featPulse) {
		return
	}
	finishedCount := 0
	finisherName := ""
	for _, r := range runs {
		if r.Status != "finished" || r.DurationSecs <= 0 {
			continue
		}
		finishedCount++
		if r.PlayerID == finisherPlayerID {
			finisherName = r.PlayerName
			continue
		}
		if r.DurationSecs <= secs {
			return // someone else already posted an equal or faster time
		}
	}
	if finisherName == "" {
		return
	}
	opts := &tele.SendOptions{
		ParseMode:             tele.ModeHTML,
		DisableNotification:   true,
		DisableWebPagePreview: true,
		AllowWithoutReply:     true,
	}
	if d.MsgID.Valid && d.MsgID.Int64 != 0 {
		opts.ReplyTo = &tele.Message{ID: int(d.MsgID.Int64)}
	}
	text := dailyLeaderPulseText(finisherName, secs, finishedCount == 1)
	if _, err := b.tb.Send(tele.ChatID(d.ChatID), text, opts); err != nil {
		log.Printf("postDailyLeaderPulse %d: %v", d.ID, err)
	}
}

// setReactionParams builds Telegram Bot API's setMessageReaction payload.
func setReactionParams(chatID, msgID int64, emoji string) map[string]any {
	return map[string]any{
		"chat_id":    chatID,
		"message_id": msgID,
		"reaction": []map[string]string{
			{"type": "emoji", "emoji": emoji},
		},
	}
}

// reactToResult adds one expressive emoji reaction to a notable result post
// (best-effort; silent on error or unremarkable games).
func (b *Bot) reactToResult(game *storage.Game, msg *tele.Message) {
	if b.tb == nil || msg == nil || msg.ID == 0 || !b.featureOn(game.ChatID, featPulse) {
		return
	}
	emoji := b.pickResultReaction(game)
	if emoji == "" {
		return
	}
	if _, err := b.tb.Raw("setMessageReaction", setReactionParams(game.ChatID, int64(msg.ID), emoji)); err != nil {
		log.Printf("reactToResult %d (%s): %v", game.ID, emoji, err)
	}
}

// pickResultReaction chooses a single reaction emoji for a completed game by
// priority: crown change (👑) > speed record / PB (⚡) > photo-finish or drama
// (😱) > active or broken >=3 win streak (🔥). "" for an ordinary game.
func (b *Bot) pickResultReaction(game *storage.Game) string {
	// 1. Eternal Elo crown changed hands.
	if games, err := b.st.GamesForRating(game.ChatID); err == nil && len(games) >= historyCrownMinGames {
		r := domain.ComputeRatingsActive(games, b.activePlayerSet(game.ChatID))
		for i := range r.PerGame {
			gr := r.PerGame[i]
			if gr.GameID == game.ID && gr.CrownBefore != 0 && gr.CrownAfter != 0 && gr.CrownBefore != gr.CrownAfter {
				return "👑"
			}
		}
	}

	rows, err := b.st.GameResults(game.ID)
	if err != nil || len(rows) == 0 {
		return ""
	}

	// 2. Personal best or chat speed record at this difficulty.
	if game.Difficulty.Valid && game.Difficulty.String != "" {
		diff := game.Difficulty.String
		for _, r := range rows {
			if r.Rank < 1 || r.Duration <= 0 {
				continue
			}
			if prev, perr := b.st.BestSecsBefore(game.ChatID, r.PlayerID, diff, game.ID); perr == nil && prev > 0 && r.Duration < prev {
				return "⚡"
			}
			if prevChat, cerr := b.st.ChatBestSecsBefore(game.ChatID, diff, game.ID); cerr == nil && prevChat != nil && r.Duration < prevChat.Duration {
				return "⚡"
			}
		}
	}

	// 3. Photo-finish (<= 5s gap between 1st and 2nd) or race drama highlight.
	if len(rows) >= 2 && rows[0].Rank == 1 && rows[1].Rank == 2 && rows[0].Duration > 0 && rows[1].Duration > 0 {
		if gap := rows[1].Duration - rows[0].Duration; gap >= 0 && gap <= 5 {
			return "😱"
		}
	}
	if evs, err := b.st.GameEvents(game.ChatID, game.ID, evDramaShown); err == nil && len(evs) > 0 {
		return "😱"
	}

	// 4. Seasonal win streak >= 3 or a broken >= 3 win streak.
	if _, isDuel, err := b.st.DuelTargetID(game.ID); err == nil && !isDuel {
		if rows[0].Rank == 1 {
			if ranks, rerr := b.st.RecentRanks(game.ChatID, rows[0].PlayerID); rerr == nil && domain.WinStreak(ranks) >= 3 {
				return "🔥"
			}
		}
		for _, r := range rows[1:] {
			if ranks, rerr := b.st.RecentRanks(game.ChatID, r.PlayerID); rerr == nil && len(ranks) > 1 && domain.WinStreak(ranks[1:]) >= 3 {
				return "🔥"
			}
		}
	}
	return ""
}
