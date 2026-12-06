package bot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

func testRecordTimedGame(t *testing.T, st *storage.Store, chat, seasonID int64, diff, completedAt string, duel bool, order []struct {
	id  int64
	sec int64
}) int64 {
	t.Helper()
	gid, err := st.CreatePendingGame(chat, seasonID, 1, diff, "hardcore")
	if err != nil {
		t.Fatal(err)
	}
	if duel && len(order) >= 2 {
		_ = st.SetDuelTarget(gid, order[1].id)
	}
	for _, p := range order {
		if p.sec < 0 {
			_ = st.AddDNF(gid, p.id)
		} else {
			_ = st.AddPickTimed(gid, p.id, p.sec)
		}
	}
	se, _ := st.SeasonByID(seasonID)
	if err := st.FinalizeGame(gid, se.PointsTable); err != nil {
		t.Fatal(err)
	}
	if completedAt != "" {
		if err := st.SetGameCompletedAt(gid, completedAt); err != nil {
			t.Fatal(err)
		}
	}
	return gid
}

func TestNudgeHistoryWeekdayAndNoveltyCap(t *testing.T) {
	st := openTempStore(t)
	const chat = int64(-9201)
	_ = st.EnsureChat(chat, 1)
	se, _ := st.ActiveSeason(chat)
	vova, _, _ := st.RegisterPlayer(chat, 1, "Вова")
	dima, _, _ := st.RegisterPlayer(chat, 2, "Дима")
	b := &Bot{st: st}
	loc := loadLoc("Asia/Bishkek")

	// Seed 5 Fridays (UTC 15:00 = 21:00 local Friday): Вова wins 4, Дима wins 1.
	fridays := []string{
		"2026-09-11 15:00:00",
		"2026-09-18 15:00:00",
		"2026-09-25 15:00:00",
		"2026-10-02 15:00:00",
		"2026-10-09 15:00:00",
	}
	for i, ts := range fridays {
		w, l := vova.ID, dima.ID
		if i == 0 {
			w, l = dima.ID, vova.ID
		}
		testRecordTimedGame(t, st, chat, se.ID, "medium", ts, false, []struct {
			id  int64
			sec int64
		}{{w, 200}, {l, 240}})
	}

	now := time.Date(2026, 10, 16, 20, 0, 0, 0, loc) // Friday
	line, kind := b.nudgeHistoryLine(chat, now, loc)
	if kind != "weekday" || !strings.Contains(line, "По пятницам лидирует <b>Вова</b>: 4 из 5") {
		t.Fatalf("nudgeHistoryLine = (%q, %q)", kind, line)
	}
	if strings.ContainsAny(line, "!—–") {
		t.Errorf("no ! or long dashes: %q", line)
	}

	// Log weekday as just used: novelty cap must skip weekday and pick pair_streak (Вова won last 4 in a row).
	b.logEvent(storage.Event{ChatID: chat, Kind: evHistoryNudge, Detail: "weekday"})
	line2, kind2 := b.nudgeHistoryLine(chat, now, loc)
	if kind2 != "pair_streak" || !strings.Contains(line2, "<b>Вова</b> выше <b>Дима</b> уже 4 партии подряд") {
		t.Fatalf("after novelty cap = (%q, %q)", kind2, line2)
	}

	// Switch off featHistory -> empty.
	_ = st.SetFeature(chat, featHistory, false)
	if l, k := b.nudgeHistoryLine(chat, now, loc); l != "" || k != "" {
		t.Errorf("disabled featHistory returned (%q, %q)", k, l)
	}
}

func TestDuelHistoryAndDifficultyLeaderStakes(t *testing.T) {
	st := openTempStore(t)
	const chat = int64(-9202)
	_ = st.EnsureChat(chat, 1)
	se, _ := st.ActiveSeason(chat)
	_ = st.UpdateSeasonTarget(se.ID, 500) // avoid close-season stake
	vova, _, _ := st.RegisterPlayer(chat, 1, "Вова")
	dima, _, _ := st.RegisterPlayer(chat, 2, "Дима")
	sasha, _, _ := st.RegisterPlayer(chat, 3, "Саша")
	b := &Bot{st: st}

	// 5 hard games: Саша wins 3 (best 258s), Вова wins 2 -> Саша 60% on Hard.
	for i := 0; i < 5; i++ {
		if i%2 == 0 {
			testRecordTimedGame(t, st, chat, se.ID, "hard", "", false, []struct {
				id  int64
				sec int64
			}{{sasha.ID, int64(258 + i*5)}, {vova.ID, 310}, {dima.ID, 330}})
		} else {
			testRecordTimedGame(t, st, chat, se.ID, "hard", "", false, []struct {
				id  int64
				sec int64
			}{{vova.ID, 290}, {sasha.ID, 300}, {dima.ID, 340}})
		}
	}

	duelLine := b.duelHistoryLine(chat, sasha.ID, vova.ID, sasha.Name, vova.Name)
	if !strings.Contains(duelLine, "В личных встречах: <b>Саша 3 : 2 Вова</b>") {
		t.Errorf("duelHistoryLine = %q", duelLine)
	}

	fallback, kind := b.stakesHistoryFallback(chat, "hard")
	if kind != "diff_leader" || !strings.Contains(fallback, "На Hard исторически лучший темп: <b>Саша</b> (60% побед, рекорд 4:18)") {
		t.Errorf("stakesHistoryFallback = (%q, %q)", kind, fallback)
	}
	if strings.ContainsAny(fallback, "!—–") {
		t.Errorf("no ! or long dashes: %q", fallback)
	}
}

func TestHistoryFooterBrokenStreakAndChatWinStreak(t *testing.T) {
	st := openTempStore(t)
	const chat = int64(-9203)
	_ = st.EnsureChat(chat, 1)
	se, _ := st.ActiveSeason(chat)
	vova, _, _ := st.RegisterPlayer(chat, 1, "Вова")
	dima, _, _ := st.RegisterPlayer(chat, 2, "Дима")
	b := &Bot{st: st}

	// Вова wins 4 in a row -> hits all-time chat win streak record on game 4.
	var g4 int64
	for i := 0; i < 4; i++ {
		g4 = testRecordTimedGame(t, st, chat, se.ID, "medium", "", false, []struct {
			id  int64
			sec int64
		}{{vova.ID, 210}, {dima.ID, 250}})
	}
	game4, _ := st.GameByID(g4)
	foot4 := b.historyFooter(game4)
	if !strings.Contains(foot4, "<b>Вова</b>: 4 победы подряд · лучший стрик в истории чата") {
		t.Errorf("game4 historyFooter = %q", foot4)
	}

	// Game 5: Дима finally beats Вова after 4 losses -> broken personal H2H streak.
	g5 := testRecordTimedGame(t, st, chat, se.ID, "medium", "", false, []struct {
		id  int64
		sec int64
	}{{dima.ID, 195}, {vova.ID, 220}})
	game5, _ := st.GameByID(g5)
	foot5 := b.historyFooter(game5)
	if !strings.Contains(foot5, "Впервые за 5 партий: <b>Дима</b> выше <b>Вова</b>") {
		t.Errorf("game5 historyFooter = %q", foot5)
	}
}

func TestPostHistoryMilestonesRecordAndCrownPings(t *testing.T) {
	const chat = int64(-9204)
	var mu sync.Mutex
	var sent []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			mu.Lock()
			sent = append(sent, payload)
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":777,"chat":{"id":-9204,"type":"group"}}}`))
	}))
	defer srv.Close()

	tb, err := tele.NewBot(tele.Settings{Token: "1:test", URL: srv.URL, Offline: true})
	if err != nil {
		t.Fatalf("tele.NewBot: %v", err)
	}
	st := openTempStore(t)
	_ = st.EnsureChat(chat, 1)
	se, _ := st.ActiveSeason(chat)
	vova, _, _ := st.RegisterPlayer(chat, 101, "Вова")
	dima, _, _ := st.RegisterPlayer(chat, 102, "Дима")
	b := &Bot{st: st, tb: tb}

	// Build rating history: Вова leads 3-1 after 4 games (Crown = Вова), then Дима takes game 5.
	old := time.Now().UTC().Add(-15 * 24 * time.Hour).Format("2006-01-02 15:04:05")
	testRecordTimedGame(t, st, chat, se.ID, "medium", old, false, []struct {
		id  int64
		sec int64
	}{{vova.ID, 193}, {dima.ID, 240}}) // Вова sets 3:13 chat record 15 days ago
	testRecordTimedGame(t, st, chat, se.ID, "medium", old, false, []struct {
		id  int64
		sec int64
	}{{vova.ID, 210}, {dima.ID, 240}})
	testRecordTimedGame(t, st, chat, se.ID, "medium", old, false, []struct {
		id  int64
		sec int64
	}{{vova.ID, 210}, {dima.ID, 240}})
	testRecordTimedGame(t, st, chat, se.ID, "medium", old, false, []struct {
		id  int64
		sec int64
	}{{dima.ID, 210}, {vova.ID, 240}})

	// Game 5: Дима wins in 188s (3:08) -> steals Вова's 15-day record AND steals the eternal crown!
	nowTS := time.Now().UTC().Format("2006-01-02 15:04:05")
	g5 := testRecordTimedGame(t, st, chat, se.ID, "medium", nowTS, false, []struct {
		id  int64
		sec int64
	}{{dima.ID, 188}, {vova.ID, 220}})
	game5, _ := st.GameByID(g5)

	b.postHistoryMilestones(game5, &tele.Message{ID: 500})
	// Second call must dedupe via bot_events.
	b.postHistoryMilestones(game5, &tele.Message{ID: 500})

	mu.Lock()
	got := slices.Clone(sent)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("expected 2 milestone alerts (record + crown), got %d: %+v", len(got), got)
	}
	allText := got[0]["text"].(string) + "\n" + got[1]["text"].(string)
	for _, want := range []string{
		"Новый рекорд чата на Medium: 3:08",
		"снимает 5 с с рекорда",
		`<a href="tg://user?id=101">Вова</a>`,
		"держался 15 дней",
		"Смена вечной короны",
		"<b>Дима</b> обходит",
	} {
		if !strings.Contains(allText, want) {
			t.Errorf("milestone alerts missing %q in:\n%s", want, allText)
		}
	}
	if strings.ContainsAny(allText, "!—–") {
		t.Errorf("no ! or long dashes in milestone alerts: %q", allText)
	}
}

func TestWeekHistoryLine(t *testing.T) {
	st := openTempStore(t)
	const chat = int64(-9205)
	_ = st.EnsureChat(chat, 1)
	se, _ := st.ActiveSeason(chat)
	vova, _, _ := st.RegisterPlayer(chat, 1, "Вова")
	dima, _, _ := st.RegisterPlayer(chat, 2, "Дима")
	b := &Bot{st: st}

	now := time.Date(2026, 10, 19, 10, 0, 0, 0, time.UTC)
	since := now.Add(-7 * 24 * time.Hour)
	prevWeek := since.Add(-2 * 24 * time.Hour).Format("2006-01-02 15:04:05")
	thisWeek := now.Add(-2 * 24 * time.Hour).Format("2006-01-02 15:04:05")

	// Previous week: 1 game (Вова wins).
	testRecordTimedGame(t, st, chat, se.ID, "medium", prevWeek, false, []struct {
		id  int64
		sec int64
	}{{vova.ID, 200}, {dima.ID, 220}})
	// This week: 3 games (Дима wins all 3 -> +Elo climber, +2 games vs previous week).
	for i := 0; i < 3; i++ {
		testRecordTimedGame(t, st, chat, se.ID, "medium", thisWeek, false, []struct {
			id  int64
			sec int64
		}{{dima.ID, 200}, {vova.ID, 220}})
	}

	line := b.weekHistoryLine(chat, since, now)
	for _, want := range []string{"Неделя в контексте:", "3 игры (на 2 больше прошлой)", "главный прогресс по Elo: <b>Дима</b> (+"} {
		if !strings.Contains(line, want) {
			t.Errorf("weekHistoryLine missing %q in: %q", want, line)
		}
	}
}
