package domain

import (
	"fmt"
	"time"
)

// Weekly league quests: three deterministic missions per ISO week, one from
// each category (habit/team, sudoku skill, rivalry/tempo). Progress is derived
// purely from the week's completed games, so edits and deletes self-heal.
const (
	QuestCleanBoards   = "clean_boards"
	QuestActiveDays    = "active_days"
	QuestFullHouse     = "full_house"
	QuestHardTech      = "hard_tech"
	QuestHardDiff      = "hard_diff"
	QuestCleanHardcore = "clean_hardcore"
	QuestDuels         = "duels"
	QuestCloseFinish   = "close_finish"
	QuestPaceBeat      = "pace_beat"
)

const questCloseGapSecs = 30

// QuestSpec defines one quest template in the weekly pool.
type QuestSpec struct {
	Key         string
	Title       string
	Description string
	Target      int
}

// QuestGame is one completed game inside the ISO week.
type QuestGame struct {
	ID         int64
	At         time.Time
	Duel       bool
	Difficulty string
	Mode       string
	HardTech   bool // board needed a technique beyond singles
	Results    []TitleResult
}

// QuestInput is everything needed to evaluate a chat's weekly quests.
type QuestInput struct {
	ChatID        int64
	Year          int // ISO year
	Week          int // ISO week (1..53)
	Loc           *time.Location
	ActivePlayers int // current active players in the chat
	Games         []QuestGame
	PaceGames     int // distinct games with a personal pace win this week
}

// QuestProgress is one active weekly quest with its current progress.
type QuestProgress struct {
	Key         string
	Title       string
	Description string
	Cur         int
	Target      int
	Done        bool
}

var (
	questPoolHabit = []QuestSpec{
		{Key: QuestCleanBoards, Title: "Чистая серия", Description: "3 сезонные доски без брошенных", Target: 3},
		{Key: QuestActiveDays, Title: "Ритм недели", Description: "сыграть в 4 разных дня недели", Target: 4},
		{Key: QuestFullHouse, Title: "Все в сборе", Description: "3 партии полным составом", Target: 3},
	}
	questPoolSkill = []QuestSpec{
		{Key: QuestHardTech, Title: "Сложная логика", Description: "2 доски с техникой сложнее одиночек", Target: 2},
		{Key: QuestHardDiff, Title: "Уровень выше", Description: "1 партия на Hard или Extreme", Target: 1},
		{Key: QuestCleanHardcore, Title: "Железные нервы", Description: "2 чистые доски на Hardcore", Target: 2},
	}
	questPoolRivalry = []QuestSpec{
		{Key: QuestDuels, Title: "Дуэльный вечер", Description: "сыграть 2 дуэли", Target: 2},
		{Key: QuestCloseFinish, Title: "Фотофиниш", Description: "финиш в пределах 30 с друг от друга", Target: 1},
		{Key: QuestPaceBeat, Title: "Быстрее нормы", Description: "2 партии быстрее своей обычной нормы", Target: 2},
	}
)

// WeekKey returns the canonical identifier of an ISO week, e.g. "2026-W49".
func WeekKey(year, week int) string {
	return fmt.Sprintf("%04d-W%02d", year, week)
}

// ISOWeekBounds returns the UTC [start, end) of the chat-local ISO week
// containing now (Monday 00:00 local to next Monday 00:00 local).
func ISOWeekBounds(now time.Time, loc *time.Location) (start, end time.Time, year, week int) {
	local := now.In(loc)
	year, week = local.ISOWeek()
	wd := int(local.Weekday())
	if wd == 0 {
		wd = 7 // Sunday -> 7
	}
	monday := time.Date(local.Year(), local.Month(), local.Day()-(wd-1), 0, 0, 0, 0, loc)
	return monday.UTC(), monday.AddDate(0, 0, 7).UTC(), year, week
}

// WeeklyQuests picks the 3 deterministic quests for (chatID, year, week).
func WeeklyQuests(chatID int64, year, week int) []QuestSpec {
	// Mix chatID, year and week with distinct multipliers so adjacent weeks
	// rotate cleanly without repeating the same triple.
	seed := uint64(chatID)*2654435761 ^ uint64(year)*1000003 ^ uint64(week)*97
	i0 := int((seed + uint64(week)) % uint64(len(questPoolHabit)))
	i1 := int((seed/7 + uint64(week)) % uint64(len(questPoolSkill)))
	i2 := int((seed/31 + uint64(week)) % uint64(len(questPoolRivalry)))
	return []QuestSpec{questPoolHabit[i0], questPoolSkill[i1], questPoolRivalry[i2]}
}

// EvaluateQuests computes progress for the chat's 3 active weekly quests.
func EvaluateQuests(in QuestInput) []QuestProgress {
	specs := WeeklyQuests(in.ChatID, in.Year, in.Week)
	loc := in.Loc
	if loc == nil {
		loc = time.UTC
	}
	fullNeed := max(2, in.ActivePlayers)

	days := map[string]bool{}
	cleanBoards, fullHouse, hardTech, hardDiff, cleanHardcore, duels, closeFin := 0, 0, 0, 0, 0, 0, 0

	for _, g := range in.Games {
		days[g.At.In(loc).Format("2006-01-02")] = true
		if g.Duel {
			duels++
		}
		clean := isCleanGame(g)
		if !g.Duel && clean {
			cleanBoards++
			if g.Mode == "hardcore" {
				cleanHardcore++
			}
		}
		if len(g.Results) >= fullNeed && hasFinisher(g) {
			fullHouse++
		}
		if g.HardTech && hasFinisher(g) {
			hardTech++
		}
		if (g.Difficulty == "hard" || g.Difficulty == "extreme") && hasFinisher(g) {
			hardDiff++
		}
		if hasCloseFinish(g.Results) {
			closeFin++
		}
	}

	curByKey := map[string]int{
		QuestCleanBoards:   cleanBoards,
		QuestActiveDays:    len(days),
		QuestFullHouse:     fullHouse,
		QuestHardTech:      hardTech,
		QuestHardDiff:      hardDiff,
		QuestCleanHardcore: cleanHardcore,
		QuestDuels:         duels,
		QuestCloseFinish:   closeFin,
		QuestPaceBeat:      in.PaceGames,
	}

	out := make([]QuestProgress, len(specs))
	for i, sp := range specs {
		cur := curByKey[sp.Key]
		done := cur >= sp.Target
		if cur > sp.Target {
			cur = sp.Target
		}
		out[i] = QuestProgress{
			Key:         sp.Key,
			Title:       sp.Title,
			Description: sp.Description,
			Cur:         cur,
			Target:      sp.Target,
			Done:        done,
		}
	}
	return out
}

func hasFinisher(g QuestGame) bool {
	for _, r := range g.Results {
		if r.Rank > 0 {
			return true
		}
	}
	return false
}

func isCleanGame(g QuestGame) bool {
	if len(g.Results) == 0 {
		return false
	}
	for _, r := range g.Results {
		if r.Rank == 0 {
			return false
		}
	}
	return true
}

func hasCloseFinish(results []TitleResult) bool {
	for i := 1; i < len(results); i++ {
		hi, lo := results[i-1], results[i]
		if hi.Rank < 1 || lo.Rank != hi.Rank+1 || hi.Secs <= 0 || lo.Secs <= 0 {
			continue
		}
		if gap := lo.Secs - hi.Secs; gap >= 0 && gap <= questCloseGapSecs {
			return true
		}
	}
	return false
}
