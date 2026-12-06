package bot

import (
	"fmt"
	"log"
	"strings"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/domain"
	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

// featHistory turns on the historical commentator: ESPN-style historical facts
// in evening nudges, pre-game / duel cards, post-game footers, weekly digests,
// plus rare Strava-style milestone alerts when a chat speed record or the
// eternal crown changes hands.
const featHistory = "history"

const (
	// evHistoryNudge logs the kind of historical line included in a daily nudge
	// ("weekday", "h2h_tie", "pair_streak", "drought") for the novelty cap.
	evHistoryNudge = "history_nudge"
	// evHistoryAlert logs a posted milestone alert ("chat_record", "crown_change")
	// per game so it never fires twice.
	evHistoryAlert = "history_alert"
)

const (
	historyWeekdayLookbackDays = 90
	historyWeekdayMinGames     = 4
	historyWeekdayMinWins      = 3
	historyH2HMinShared        = 8
	historyPairStreakMin       = 4
	historyDroughtMin          = 5
	historyDroughtMinWins      = 2
	historyDiffMinGames        = 5
	historyDuelH2HMin          = 4
	historyRecordMinAge        = 3 * 24 * time.Hour
	historyCrownMinGames       = 5
	historyChatStreakMin       = 4
	historyWeeklyEloMinGain    = 5
)

type historyCandidate struct {
	kind string
	line string
}

// weekdayDativePlural names a weekday in Russian "По ..." form.
func weekdayDativePlural(wd time.Weekday) string {
	switch wd {
	case time.Monday:
		return "По понедельникам"
	case time.Tuesday:
		return "По вторникам"
	case time.Wednesday:
		return "По средам"
	case time.Thursday:
		return "По четвергам"
	case time.Friday:
		return "По пятницам"
	case time.Saturday:
		return "По субботам"
	default:
		return "По воскресеньям"
	}
}

// nudgeHistoryLine picks at most one high-signal historical fact for today's
// smart evening nudge, respecting the novelty cap (never repeating the same
// fact kind two nudges in a row). Pure/read-only: the caller logs
// evHistoryNudge only if the nudge actually sends.
func (b *Bot) nudgeHistoryLine(chatID int64, now time.Time, loc *time.Location) (line, kind string) {
	if !b.featureOn(chatID, featHistory) {
		return "", ""
	}
	var cands []historyCandidate
	if l := b.weekdayKingLine(chatID, now, loc); l != "" {
		cands = append(cands, historyCandidate{kind: "weekday", line: l})
	}
	if l := b.closeH2HLine(chatID, false); l != "" {
		cands = append(cands, historyCandidate{kind: "h2h_tie", line: l})
	}
	if l := b.activePairStreakLine(chatID); l != "" {
		cands = append(cands, historyCandidate{kind: "pair_streak", line: l})
	}
	if l := b.droughtLine(chatID); l != "" {
		cands = append(cands, historyCandidate{kind: "drought", line: l})
	}
	if l := b.duelDroughtLine(chatID, now); l != "" {
		cands = append(cands, historyCandidate{kind: "duel_drought", line: l})
	}
	if len(cands) == 0 {
		return "", ""
	}
	lastKind := ""
	if evs, err := b.st.RecentEvents(chatID, evHistoryNudge, 1); err == nil && len(evs) > 0 {
		lastKind = evs[0].Detail
	}
	for _, c := range cands {
		if c.kind != lastKind {
			return c.line, c.kind
		}
	}
	return "", "" // novelty cap: silence beats repeating the exact same fact kind
}

// weekdayKingLine reports who historically dominates today's weekday over the
// last 90 days (excluding today).
func (b *Bot) weekdayKingLine(chatID int64, now time.Time, loc *time.Location) string {
	todayStart, _ := localDayBounds(now, loc)
	since := todayStart.AddDate(0, 0, -historyWeekdayLookbackDays)
	wins, err := b.st.CompletedSeasonalWinnersSince(chatID, fmtDBTime(since))
	if err != nil {
		log.Printf("weekdayKingLine: %v", err)
		return ""
	}
	targetWD := now.In(loc).Weekday()
	total := 0
	counts := map[int64]int{}
	names := map[int64]string{}
	for _, w := range wins {
		t, err := parseDBTime(w.CompletedAt)
		if err != nil || !t.Before(todayStart) {
			continue
		}
		if t.In(loc).Add(-nudgeDayStart).Weekday() != targetWD {
			continue
		}
		total++
		counts[w.PlayerID]++
		names[w.PlayerID] = w.PlayerName
	}
	if total < historyWeekdayMinGames {
		return ""
	}
	var bestID int64
	bestN := 0
	tie := false
	for pid, n := range counts {
		switch {
		case n > bestN:
			bestID, bestN, tie = pid, n, false
		case n == bestN:
			tie = true
		}
	}
	if tie || bestN < historyWeekdayMinWins || bestN*100 < total*60 {
		return ""
	}
	return fmt.Sprintf("📅 %s лидирует <b>%s</b>: %d из %d последних. Сегодня сломаете серию?",
		weekdayDativePlural(targetWD), esc(names[bestID]), bestN, total)
}

// closeH2HLine finds the closest all-time head-to-head pair (|wA - wB| <= 1,
// at least historyH2HMinShared decided games). When preGame is true, it frames
// the line for a pre-game card.
func (b *Bot) closeH2HLine(chatID int64, preGame bool) string {
	players, err := b.st.ListPlayers(chatID)
	if err != nil || len(players) < 2 {
		return ""
	}
	var bestA, bestB string
	bestWA, bestWB := 0, 0
	bestShared := 0
	for i := 0; i < len(players); i++ {
		for j := i + 1; j < len(players); j++ {
			a, plB := players[i], players[j]
			hist, err := b.st.PairHistory(chatID, a.ID, plB.ID)
			if err != nil || len(hist) < historyH2HMinShared {
				continue
			}
			wA, wB := countPairWins(hist, a.ID)
			diff := wA - wB
			if diff < 0 {
				diff = -diff
			}
			if diff > 1 {
				continue
			}
			if len(hist) > bestShared {
				bestShared = len(hist)
				if wA >= wB {
					bestA, bestB, bestWA, bestWB = a.Name, plB.Name, wA, wB
				} else {
					bestA, bestB, bestWA, bestWB = plB.Name, a.Name, wB, wA
				}
			}
		}
	}
	if bestShared == 0 {
		return ""
	}
	if bestWA == bestWB {
		if preGame {
			return fmt.Sprintf("⚔️ Исторический счёт <b>%s %d : %d %s</b> · на кону лидерство в личных встречах",
				esc(bestA), bestWA, bestWB, esc(bestB))
		}
		return fmt.Sprintf("⚔️ Исторический счёт <b>%s %d : %d %s</b> · следующая игра выведет вперёд",
			esc(bestA), bestWA, bestWB, esc(bestB))
	}
	return fmt.Sprintf("⚔️ Исторический счёт <b>%s %d : %d %s</b> · одна игра до равенства",
		esc(bestA), bestWA, bestWB, esc(bestB))
}

// activePairStreakLine finds the longest active H2H dominance streak among
// active players (>= historyPairStreakMin games in a row).
func (b *Bot) activePairStreakLine(chatID int64) string {
	players, err := b.st.ListPlayers(chatID)
	if err != nil || len(players) < 2 {
		return ""
	}
	var domName, subName string
	bestStreak := 0
	for i := 0; i < len(players); i++ {
		for j := i + 1; j < len(players); j++ {
			a, plB := players[i], players[j]
			hist, err := b.st.PairHistory(chatID, a.ID, plB.ID)
			if err != nil || len(hist) < historyPairStreakMin {
				continue
			}
			winID, streak := headPairStreak(hist)
			if streak < historyPairStreakMin || streak <= bestStreak {
				continue
			}
			bestStreak = streak
			if winID == a.ID {
				domName, subName = a.Name, plB.Name
			} else {
				domName, subName = plB.Name, a.Name
			}
		}
	}
	if bestStreak == 0 {
		return ""
	}
	return fmt.Sprintf("🔥 <b>%s</b> выше <b>%s</b> уже %d %s подряд · пора брать реванш",
		esc(domName), esc(subName), bestStreak, plural(bestStreak, "партию", "партии", "партий"))
}

// droughtLine finds the longest active win drought (>= historyDroughtMin
// seasonal games without a win) among players with career wins.
func (b *Bot) droughtLine(chatID int64) string {
	players, err := b.st.ListPlayers(chatID)
	if err != nil || len(players) < 2 {
		return ""
	}
	bestName := ""
	bestLen := 0
	for _, p := range players {
		wins, _, _, err := b.st.CareerStats(chatID, p.ID)
		if err != nil || wins < historyDroughtMinWins {
			continue
		}
		ranks, err := b.st.RecentRanks(chatID, p.ID)
		if err != nil {
			continue
		}
		drought := 0
		for _, r := range ranks {
			if r == 1 {
				break
			}
			drought++
		}
		if drought >= historyDroughtMin && drought > bestLen {
			bestLen, bestName = drought, p.Name
		}
	}
	if bestName == "" {
		return ""
	}
	return fmt.Sprintf("🏜 <b>%s</b> без побед уже %d %s подряд · шанс прервать серию",
		esc(bestName), bestLen, plural(bestLen, "партию", "партии", "партий"))
}

// duelHistoryLine renders the all-time head-to-head context under a duel
// challenge card, "" if the pair has fewer than historyDuelH2HMin shared games.
func (b *Bot) duelHistoryLine(chatID, aID, bID int64, aName, bName string) string {
	if !b.featureOn(chatID, featHistory) {
		return ""
	}
	hist, err := b.st.PairHistory(chatID, aID, bID)
	if err != nil || len(hist) < historyDuelH2HMin {
		return ""
	}
	wA, wB := countPairWins(hist, aID)
	line := fmt.Sprintf("⚔️ В личных встречах: <b>%s %d : %d %s</b>", esc(aName), wA, wB, esc(bName))
	if winID, streak := headPairStreak(hist); streak >= 2 {
		who := bName
		if winID == aID {
			who = aName
		}
		line += fmt.Sprintf(" · последние %d за <b>%s</b>", streak, esc(who))
	}
	return line
}

// stakesHistoryFallback provides an ESPN-style historical line for a new game
// card when no hot seasonal stake applies.
func (b *Bot) stakesHistoryFallback(chatID int64, difficulty string) (line, kind string) {
	if !b.featureOn(chatID, featHistory) {
		return "", ""
	}
	if difficulty != "" {
		if leaders, err := b.st.DifficultyLeaders(chatID, difficulty); err == nil {
			for _, l := range leaders {
				if l.Games >= historyDiffMinGames && l.Wins*100 >= l.Games*50 {
					pct := (l.Wins*100 + l.Games/2) / l.Games
					out := fmt.Sprintf("📊 На %s исторически лучший темп: <b>%s</b> (%d%% побед",
						titleCase(difficulty), esc(l.Name), pct)
					if l.BestSecs > 0 {
						out += ", рекорд " + fmtDuration(l.BestSecs)
					}
					return out + ")", "diff_leader"
				}
			}
		}
	}
	if l := b.closeH2HLine(chatID, true); l != "" {
		return l, "h2h_tie"
	}
	if l := b.activePairStreakLine(chatID); l != "" {
		return l, "pair_streak"
	}
	return "", ""
}

// historyFooter renders at most one inline ESPN-style historical line under a
// finished game's result post (no @-pings): either a new chat-wide win-streak
// record, or a snapped personal head-to-head dominance streak.
func (b *Bot) historyFooter(game *storage.Game) string {
	if !b.featureOn(game.ChatID, featHistory) {
		return ""
	}
	rows, err := b.st.GameResults(game.ID)
	if err != nil || len(rows) < 2 {
		return ""
	}
	if _, isDuel, err := b.st.DuelTargetID(game.ID); err == nil && !isDuel {
		if line := b.chatWinStreakRecordLine(game.ChatID, rows); line != "" {
			return "\n\n" + line
		}
	}
	if line := b.brokenPairStreakLine(game.ChatID, game.ID, rows); line != "" {
		return "\n\n" + line
	}
	return ""
}

// chatWinStreakRecordLine fires when the seasonal winner hits a new all-time
// best win streak for the entire chat (>= historyChatStreakMin).
func (b *Bot) chatWinStreakRecordLine(chatID int64, rows []storage.ResultRow) string {
	if len(rows) == 0 || rows[0].Rank != 1 {
		return ""
	}
	winner := rows[0]
	ranks, err := b.st.RecentRanks(chatID, winner.PlayerID)
	if err != nil || len(ranks) < historyChatStreakMin {
		return ""
	}
	cur := domain.WinStreak(ranks)
	if cur < historyChatStreakMin || cur <= domain.LongestWinRun(ranks[1:]) {
		return ""
	}
	players, err := b.st.ListPlayers(chatID)
	if err != nil {
		return ""
	}
	for _, p := range players {
		if p.ID == winner.PlayerID {
			continue
		}
		pr, err := b.st.RecentRanks(chatID, p.ID)
		if err != nil {
			continue
		}
		if domain.LongestWinRun(pr) > cur {
			return ""
		}
	}
	return fmt.Sprintf("🏆 <b>%s</b>: %d %s подряд · лучший стрик в истории чата",
		esc(winner.Name), cur, plural(cur, "победа", "победы", "побед"))
}

// brokenPairStreakLine fires when a player finishes ahead of a rival who had
// beaten them in >= historyPairStreakMin consecutive shared games right before.
func (b *Bot) brokenPairStreakLine(chatID, gameID int64, rows []storage.ResultRow) string {
	bestBroken := 0
	var winnerName, rivalName string
	for i := 0; i < len(rows); i++ {
		if rows[i].Rank < 1 {
			continue
		}
		for j := i + 1; j < len(rows); j++ {
			if rows[j].Rank == rows[i].Rank {
				continue
			}
			hist, err := b.st.PairHistory(chatID, rows[i].PlayerID, rows[j].PlayerID)
			if err != nil || len(hist) <= historyPairStreakMin {
				continue
			}
			if hist[0].GameID != gameID || hist[0].WinnerID != rows[i].PlayerID {
				continue
			}
			prevWin, prevStreak := headPairStreak(hist[1:])
			if prevWin == rows[j].PlayerID && prevStreak >= historyPairStreakMin && prevStreak > bestBroken {
				bestBroken = prevStreak
				winnerName, rivalName = rows[i].Name, rows[j].Name
			}
		}
	}
	if bestBroken == 0 {
		return ""
	}
	n := bestBroken + 1
	return fmt.Sprintf("⚔️ Впервые за %d %s: <b>%s</b> выше <b>%s</b>",
		n, plural(n, "партию", "партии", "партий"), esc(winnerName), esc(rivalName))
}

// postHistoryMilestones posts rare Strava-style alerts (with an @-ping to the
// dethroned holder) when a game steals another player's chat speed record
// (aged >= 3 days) or steals the eternal Elo crown. Deduplicated per game via
// evHistoryAlert in bot_events.
func (b *Bot) postHistoryMilestones(game *storage.Game, replyTo *tele.Message) {
	if b.tb == nil || !b.featureOn(game.ChatID, featHistory) {
		return
	}
	sentKinds := map[string]bool{}
	if evs, err := b.st.GameEvents(game.ChatID, game.ID, evHistoryAlert); err == nil {
		for _, e := range evs {
			sentKinds[e.Detail] = true
		}
	}
	sendReply := func(kind, text string) {
		opts := &tele.SendOptions{
			ParseMode:             tele.ModeHTML,
			DisableWebPagePreview: true,
			AllowWithoutReply:     true,
		}
		if replyTo != nil && replyTo.ID != 0 {
			opts.ReplyTo = replyTo
		}
		if _, err := b.tb.Send(tele.ChatID(game.ChatID), text, opts); err != nil {
			log.Printf("postHistoryMilestones.%s %d: %v", kind, game.ID, err)
			return
		}
		b.logEvent(storage.Event{ChatID: game.ChatID, GameID: game.ID, Kind: evHistoryAlert, Detail: kind})
	}

	if !sentKinds["chat_record"] {
		if text := b.stolenChatRecordAlert(game, time.Now()); text != "" {
			sendReply("chat_record", text)
		}
	}
	if !sentKinds["crown_change"] {
		if text := b.stolenCrownAlert(game); text != "" {
			sendReply("crown_change", text)
		}
	}
}

// stolenChatRecordAlert builds the alert when a finisher beats another
// player's chat-wide speed record at game.Difficulty that stood >= 3 days.
func (b *Bot) stolenChatRecordAlert(game *storage.Game, now time.Time) string {
	if !game.Difficulty.Valid || game.Difficulty.String == "" {
		return ""
	}
	rows, err := b.st.GameResults(game.ID)
	if err != nil {
		return ""
	}
	var fastest *storage.ResultRow
	for i := range rows {
		if rows[i].Rank >= 1 && rows[i].Duration > 0 {
			if fastest == nil || rows[i].Duration < fastest.Duration {
				fastest = &rows[i]
			}
		}
	}
	if fastest == nil {
		return ""
	}
	prev, err := b.st.ChatBestSecsBefore(game.ChatID, game.Difficulty.String, game.ID)
	if err != nil || prev == nil || fastest.Duration >= prev.Duration || prev.PlayerID == fastest.PlayerID {
		return ""
	}
	prevAt, err := parseDBTime(prev.CompletedAt)
	if err != nil || now.UTC().Sub(prevAt) < historyRecordMinAge {
		return ""
	}
	days := int(now.UTC().Sub(prevAt) / (24 * time.Hour))
	holderRef := esc(prev.PlayerName)
	if holder, err := b.st.PlayerByID(prev.PlayerID); err == nil && holder != nil {
		holderRef = mention(*holder)
	}
	saved := prev.Duration - fastest.Duration
	return fmt.Sprintf("⚡ <b>Новый рекорд чата на %s: %s</b>\n<b>%s</b> снимает %s с рекорда %s (%s, держался %d %s).",
		titleCase(game.Difficulty.String), fmtDuration(fastest.Duration),
		esc(fastest.Name), secsPhrase(saved), holderRef, fmtDuration(prev.Duration),
		days, plural(days, "день", "дня", "дней"))
}

// stolenCrownAlert builds the alert when a game hands the eternal Elo crown to
// a new player, pinging the dethroned holder.
func (b *Bot) stolenCrownAlert(game *storage.Game) string {
	games, err := b.st.GamesForRating(game.ChatID)
	if err != nil || len(games) < historyCrownMinGames {
		return ""
	}
	r := domain.ComputeRatingsActive(games, b.activePlayerSet(game.ChatID))
	var gr *domain.GameRating
	for i := range r.PerGame {
		if r.PerGame[i].GameID == game.ID {
			gr = &r.PerGame[i]
			break
		}
	}
	if gr == nil || gr.CrownBefore == 0 || gr.CrownAfter == 0 || gr.CrownBefore == gr.CrownAfter {
		return ""
	}
	oldKing, err := b.st.PlayerByID(gr.CrownBefore)
	if err != nil || oldKing == nil {
		return ""
	}
	newKing, err := b.st.PlayerByID(gr.CrownAfter)
	if err != nil || newKing == nil {
		return ""
	}
	newR := gr.NewRating[gr.CrownAfter]
	oldR := gr.NewRating[gr.CrownBefore]
	if oldR == 0 {
		if pr, ok := r.Players[gr.CrownBefore]; ok {
			oldR = pr.Rating
		}
	}
	if newR == 0 {
		if pr, ok := r.Players[gr.CrownAfter]; ok {
			newR = pr.Rating
		}
	}
	return fmt.Sprintf("👑 <b>Смена вечной короны</b>\n<b>%s</b> обходит %s (%d vs %d) и забирает корону лиги.",
		esc(newKing.Name), mention(*oldKing), newR, oldR)
}

// weekHistoryLine adds a single historical context line to the weekly digest:
// week-over-week game pace and the biggest positive Elo climber of the week.
func (b *Bot) weekHistoryLine(chatID int64, since, now time.Time) string {
	if !b.featureOn(chatID, featHistory) {
		return ""
	}
	var parts []string
	curGames, err1 := b.st.CompletedBetween(chatID, fmtDBTime(since), fmtDBTime(now.UTC()))
	prevGames, err2 := b.st.CompletedBetween(chatID, fmtDBTime(since.Add(-7*24*time.Hour)), fmtDBTime(since))
	if err1 == nil && err2 == nil && curGames > 0 && prevGames > 0 {
		diff := curGames - prevGames
		switch {
		case diff > 0:
			parts = append(parts, fmt.Sprintf("%d %s (на %d больше прошлой)",
				curGames, plural(curGames, "игра", "игры", "игр"), diff))
		case diff < 0:
			parts = append(parts, fmt.Sprintf("%d %s (на %d меньше прошлой)",
				curGames, plural(curGames, "игра", "игры", "игр"), -diff))
		default:
			parts = append(parts, fmt.Sprintf("%d %s (ровно как на прошлой)",
				curGames, plural(curGames, "игра", "игры", "игр")))
		}
	}
	if climber := b.weeklyEloClimber(chatID, since); climber != "" {
		parts = append(parts, climber)
	}
	if len(parts) == 0 {
		return ""
	}
	return "\n\n📈 Неделя в контексте: " + strings.Join(parts, " · ")
}

func (b *Bot) weeklyEloClimber(chatID int64, since time.Time) string {
	all, err := b.st.GamesForRating(chatID)
	if err != nil || len(all) == 0 {
		return ""
	}
	beforeGames, err := b.st.GamesForRatingBefore(chatID, fmtDBTime(since))
	if err != nil || len(beforeGames) == 0 {
		return ""
	}
	active := b.activePlayerSet(chatID)
	nowR := domain.ComputeRatingsActive(all, active)
	prevR := domain.ComputeRatingsActive(beforeGames, active)
	var bestID int64
	bestDelta := historyWeeklyEloMinGain - 1
	for pid, cur := range nowR.Players {
		prev, ok := prevR.Players[pid]
		if !ok {
			continue
		}
		if d := cur.Rating - prev.Rating; d > bestDelta {
			bestDelta, bestID = d, pid
		}
	}
	if bestID == 0 {
		return ""
	}
	names, err := b.st.PlayerNames(chatID)
	if err != nil || names[bestID] == "" {
		return ""
	}
	return fmt.Sprintf("главный прогресс по Elo: <b>%s</b> (+%d)", esc(names[bestID]), bestDelta)
}

func countPairWins(hist []storage.PairOutcome, aID int64) (wA, wB int) {
	for _, o := range hist {
		if o.WinnerID == aID {
			wA++
		} else {
			wB++
		}
	}
	return wA, wB
}

func headPairStreak(hist []storage.PairOutcome) (winnerID int64, length int) {
	if len(hist) == 0 {
		return 0, 0
	}
	winnerID = hist[0].WinnerID
	for _, o := range hist {
		if o.WinnerID != winnerID {
			break
		}
		length++
	}
	return winnerID, length
}
