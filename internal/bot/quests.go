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

// featQuests enables weekly league quests: three deterministic missions per
// ISO week, shown on the «Вызовы» tab (/quests), celebrated when completed,
// and summarized in the Monday digest.
const featQuests = "quests"

// evQuestDone logs the first time a weekly quest is completed in an ISO week;
// detail = "<YYYY-Www>:<questKey>" so result redraws never repeat the announcement.
const evQuestDone = "quest_done"

// onQuests opens the stats hub on the weekly quests tab.
func (b *Bot) onQuests(c tele.Context) error { return b.openStatsTab(c, "quests") }

// weekQuests evaluates the chat's 3 active weekly quests for the ISO week
// containing now.
func (b *Bot) weekQuests(chatID int64, now time.Time) (quests []domain.QuestProgress, weekKey string, resetAt time.Time, err error) {
	loc := loadLoc(b.chatTZ(chatID))
	start, end, year, week := domain.ISOWeekBounds(now, loc)
	fromUTC, toUTC := fmtDBTime(start), fmtDBTime(end)
	weekKey = domain.WeekKey(year, week)

	rows, err := b.st.ResultsBetween(chatID, fromUTC, toUTC)
	if err != nil {
		return nil, weekKey, end, err
	}
	puzzles, err := b.st.PuzzlesBetween(chatID, fromUTC, toUTC)
	if err != nil {
		log.Printf("weekQuests.puzzles: %v", err)
		puzzles = nil
	}
	players, err := b.st.ListPlayers(chatID)
	if err != nil {
		log.Printf("weekQuests.players: %v", err)
	}
	games := groupQuestGames(rows, puzzles)
	paceGames := b.weekPaceGames(chatID, fromUTC, toUTC, games)
	quests = domain.EvaluateQuests(domain.QuestInput{
		ChatID:        chatID,
		Year:          year,
		Week:          week,
		Loc:           loc,
		ActivePlayers: len(players),
		Games:         games,
		PaceGames:     paceGames,
	})
	return quests, weekKey, end, nil
}

// groupQuestGames folds flat result rows into domain.QuestGame entries and
// grades stored puzzles once per game.
func groupQuestGames(rows []storage.ResultRowSince, puzzles map[int64]string) []domain.QuestGame {
	var out []domain.QuestGame
	var cur int64
	skip := false
	for i, r := range rows {
		if i == 0 || r.GameID != cur {
			cur = r.GameID
			at, err := parseDBTime(r.CompletedAt)
			if skip = err != nil; skip {
				continue
			}
			hardTech := false
			if raw := puzzles[r.GameID]; raw != "" {
				if grid, ok := domain.ParsePuzzle(raw); ok {
					gr := domain.GradePuzzle(grid)
					k := gr.Hardest()
					hardTech = !gr.Solved || (k != "" && !singles[k])
				}
			}
			out = append(out, domain.QuestGame{
				ID:         r.GameID,
				At:         at,
				Duel:       r.Duel,
				Difficulty: r.Difficulty,
				Mode:       r.Mode,
				HardTech:   hardTech,
			})
		}
		if skip {
			continue
		}
		last := &out[len(out)-1]
		last.Results = append(last.Results, domain.TitleResult{
			PlayerID: r.PlayerID,
			Rank:     r.Rank,
			Secs:     r.Secs,
		})
	}
	return out
}

// weekPaceGames counts distinct completed games in the week that triggered at
// least one pace_shown event.
func (b *Bot) weekPaceGames(chatID int64, fromUTC, toUTC string, games []domain.QuestGame) int {
	if len(games) == 0 {
		return 0
	}
	evs, err := b.st.EventsBetween(chatID, evPaceShown, fromUTC, toUTC)
	if err != nil {
		log.Printf("weekQuests.pace: %v", err)
		return 0
	}
	valid := make(map[int64]bool, len(games))
	for _, g := range games {
		valid[g.ID] = true
	}
	seen := map[int64]bool{}
	for _, e := range evs {
		if valid[e.GameID] {
			seen[e.GameID] = true
		}
	}
	return len(seen)
}

// questsText renders the /stats «Вызовы» tab.
func questsText(quests []domain.QuestProgress, now, resetAt time.Time, loc *time.Location, enabled bool) string {
	var b strings.Builder
	b.WriteString("🎯 <b>Вызовы недели</b>\n")
	if !enabled {
		b.WriteString("\n<i>Механика выключена (/settings quests on)</i>")
		return b.String()
	}
	doneCount := 0
	for _, q := range quests {
		if q.Done {
			doneCount++
		}
		b.WriteString("\n")
		if q.Done {
			fmt.Fprintf(&b, "✅ <b>%s</b> · %d/%d\n", esc(q.Title), q.Cur, q.Target)
		} else {
			fmt.Fprintf(&b, "▫️ <b>%s</b>\n%s %d/%d\n", esc(q.Title), progressBar(q.Cur, q.Target), q.Cur, q.Target)
		}
		fmt.Fprintf(&b, "<i>%s</i>\n", esc(q.Description))
	}
	b.WriteString("\n")
	if doneCount == len(quests) && len(quests) > 0 {
		b.WriteString("🏅 Все три вызова закрыты")
	} else {
		fmt.Fprintf(&b, "Выполнено: <b>%d</b> из %d · %s", doneCount, len(quests), progressBar(doneCount, len(quests)))
	}
	if days := domain.SeasonDaysLeft(resetAt, now, loc); days > 0 {
		fmt.Fprintf(&b, " · обновление через %d %s", days, daysWord(days))
	} else {
		b.WriteString(" · обновление в понедельник")
	}
	return b.String()
}

// questFooter celebrates any weekly quest newly completed by this game.
// Deduplicated per (chat, ISO week, questKey) via bot_events so edits and
// redraws never announce the same quest twice.
func (b *Bot) questFooter(game *storage.Game) string {
	if !b.featureOn(game.ChatID, featQuests) {
		return ""
	}
	now := time.Now()
	quests, weekKey, _, err := b.weekQuests(game.ChatID, now)
	if err != nil || len(quests) == 0 {
		return ""
	}
	loc := loadLoc(b.chatTZ(game.ChatID))
	start, end, _, _ := domain.ISOWeekBounds(now, loc)
	logged, err := b.st.EventsBetween(game.ChatID, evQuestDone, fmtDBTime(start), fmtDBTime(end))
	if err != nil {
		log.Printf("questFooter.events: %v", err)
		return ""
	}
	already := map[string]bool{}
	for _, e := range logged {
		already[e.Detail] = true
	}

	var lines []string
	doneTotal := 0
	for _, q := range quests {
		if !q.Done {
			continue
		}
		doneTotal++
		detail := weekKey + ":" + q.Key
		if already[detail] {
			continue
		}
		b.logEvent(storage.Event{
			ChatID: game.ChatID,
			GameID: game.ID,
			Kind:   evQuestDone,
			Detail: detail,
		})
		lines = append(lines, fmt.Sprintf("🎯 Вызов недели: <b>%s</b> (%d/%d) ✅", esc(q.Title), q.Cur, q.Target))
	}
	if len(lines) == 0 {
		return ""
	}
	if doneTotal == len(quests) {
		lines = append(lines, "🏅 Все три вызова недели закрыты")
	}
	return "\n\n" + strings.Join(lines, "\n")
}

// weekQuestsDigestLine summarizes the week's quest score for the Monday digest
// (evaluated on the day before Monday so it reflects the finished week).
func (b *Bot) weekQuestsDigestLine(chatID int64, ref time.Time) string {
	if !b.featureOn(chatID, featQuests) {
		return ""
	}
	quests, _, _, err := b.weekQuests(chatID, ref)
	if err != nil || len(quests) == 0 {
		return ""
	}
	done := 0
	var names []string
	for _, q := range quests {
		if q.Done {
			done++
			names = append(names, esc(q.Title))
		}
	}
	if done == 0 {
		return ""
	}
	line := fmt.Sprintf("\n\n🎯 <b>Вызовы недели</b>: %d из %d (%s)", done, len(quests), strings.Join(names, ", "))
	if done == len(quests) {
		line += " 🏅"
	}
	return line
}
