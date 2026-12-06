package bot

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
	"github.com/joerude/sudoku-bot-telegram/internal/usdoku"
)

func TestStartBoardCaption(t *testing.T) {
	var grid [9][9]int
	// Fill 29 givens so 52 cells are empty.
	filled := 0
	for r := 0; r < 9 && filled < 29; r++ {
		for c := 0; c < 9 && filled < 29; c++ {
			grid[r][c] = 1
			filled++
		}
	}
	g := &storage.Game{
		UsdokuCode: sql.NullString{String: "QWER", Valid: true},
		Difficulty: sql.NullString{String: "medium", Valid: true},
		Mode:       sql.NullString{String: "hardcore", Valid: true},
	}
	rec := &storage.ChatSpeedRecord{PlayerName: "Дима", Duration: 188}
	got := startBoardCaption(g, grid, rec)
	for _, want := range []string{
		"🧩 <b>Поехали · QWER · Medium · Hardcore</b>",
		"52 пустые клетки",
		"рекорд чата 3:08 (<b>Дима</b>)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("startBoardCaption missing %q in:\n%s", want, got)
		}
	}
	if strings.ContainsAny(got, "!—–") {
		t.Errorf("no ! or long dashes in caption: %q", got)
	}
	noRec := startBoardCaption(g, grid, nil)
	if strings.Contains(noRec, "рекорд чата") {
		t.Errorf("nil record must omit record segment: %q", noRec)
	}
}

func TestPulseLiveBannersAndAutoCleanup(t *testing.T) {
	const chat = int64(-9301)
	var (
		mu      sync.Mutex
		nextID  = 100
		sent    []map[string]any
		deleted []any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		mu.Lock()
		id := 0
		switch {
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			nextID++
			id = nextID
			sent = append(sent, payload)
		case strings.HasSuffix(r.URL.Path, "/deleteMessage"):
			deleted = append(deleted, payload["message_id"])
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/deleteMessage") {
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
			return
		}
		_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"chat":{"id":-9301,"type":"group"}}}`, id)
	}))
	defer srv.Close()

	tb, err := tele.NewBot(tele.Settings{Token: "1:test", URL: srv.URL, Offline: true})
	if err != nil {
		t.Fatalf("tele.NewBot: %v", err)
	}
	st := openTempStore(t)
	_ = st.EnsureChat(chat, 1)
	se, _ := st.ActiveSeason(chat)
	vova, _, _ := st.RegisterPlayer(chat, 1, "Вова")
	dima, _, _ := st.RegisterPlayer(chat, 2, "Дима")
	sasha, _, _ := st.RegisterPlayer(chat, 3, "Саша")
	_ = st.SetNick(vova.ID, "vova_u")
	_ = st.SetNick(dima.ID, "dima_u")
	_ = st.SetNick(sasha.ID, "sasha_u")

	gid, _ := st.CreatePendingGame(chat, se.ID, 1, "medium", "hardcore")
	b := &Bot{st: st, tb: tb}
	b.saveCard(gid, chat, 50, "base", "")
	defer dropLive(gid)
	defer dropPulse(gid)

	// 1. First player enters lobby -> silent banner once.
	oneIn := &usdoku.GameInfo{
		Info:    usdoku.Info{Status: "pending"},
		Players: []usdoku.Player{{Name: "vova_u"}},
	}
	b.liveUpdate(gid, oneIn, nil)
	b.liveUpdate(gid, oneIn, nil) // no duplicate

	// 2. Neck-and-neck endgame (44/50 vs 42/50) -> silent banner once.
	running := &usdoku.GameInfo{
		Info:    usdoku.Info{Status: "running", StartedAt: 1000},
		Players: []usdoku.Player{{Name: "vova_u"}, {Name: "dima_u"}, {Name: "sasha_u"}},
	}
	progClose := &usdoku.Progress{
		Open:   50,
		Solved: map[string]int{"vova_u": 44, "dima_u": 42, "sasha_u": 30},
	}
	b.liveUpdate(gid, running, progClose)
	b.liveUpdate(gid, running, progClose) // no duplicate

	// 3. First finisher while others still solve -> silent banner once.
	doneAt := int64(1192) // 192s = 3:12
	oneDone := &usdoku.GameInfo{
		Info: usdoku.Info{Status: "running", StartedAt: 1000},
		Players: []usdoku.Player{
			{Name: "vova_u", CompletedAt: &doneAt},
			{Name: "dima_u"},
			{Name: "sasha_u"},
		},
	}
	progAfter := &usdoku.Progress{
		Open:   50,
		Solved: map[string]int{"dima_u": 44, "sasha_u": 38},
	}
	b.liveUpdate(gid, oneDone, progAfter)
	b.liveUpdate(gid, oneDone, progAfter) // no duplicate

	mu.Lock()
	gotSent := append([]map[string]any(nil), sent...)
	mu.Unlock()
	if len(gotSent) != 3 {
		t.Fatalf("expected 3 silent live banners, got %d: %+v", len(gotSent), gotSent)
	}
	for i, m := range gotSent {
		if dn := fmt.Sprint(m["disable_notification"]); dn != "true" {
			t.Errorf("banner %d must be silent, got disable_notification=%v", i, m["disable_notification"])
		}
		txt, _ := m["text"].(string)
		if strings.ContainsAny(txt, "!—–") {
			t.Errorf("banner %d has forbidden punctuation: %q", i, txt)
		}
	}
	if txt := gotSent[0]["text"].(string); !strings.Contains(txt, "<b>Вова</b> уже в комнате · ждём Дима, Саша") {
		t.Errorf("lobby banner = %q", txt)
	}
	if txt := gotSent[1]["text"].(string); !strings.Contains(txt, "Ноздря в ноздрю") || !strings.Contains(txt, "разрыв 2 клетки") {
		t.Errorf("close-race banner = %q", txt)
	}
	if txt := gotSent[2]["text"].(string); !strings.Contains(txt, "<b>Вова</b> на финише за <b>3:12</b>") || !strings.Contains(txt, "Дима (88%)") {
		t.Errorf("first-finish banner = %q", txt)
	}

	// 4. Closing the card deletes all 3 transient banners.
	b.closeCard(gid)
	mu.Lock()
	delCount := len(deleted)
	mu.Unlock()
	if delCount != 3 {
		t.Errorf("cleanupPulse deleted %d banners, want 3", delCount)
	}
}

func TestPostDailyLeaderPulse(t *testing.T) {
	const chat = int64(-9302)
	var (
		mu   sync.Mutex
		sent []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			mu.Lock()
			sent = append(sent, payload)
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":200,"chat":{"id":-9302,"type":"group"}}}`))
	}))
	defer srv.Close()

	tb, err := tele.NewBot(tele.Settings{Token: "1:test", URL: srv.URL, Offline: true})
	if err != nil {
		t.Fatalf("tele.NewBot: %v", err)
	}
	st := openTempStore(t)
	_ = st.EnsureChat(chat, 1)
	b := &Bot{st: st, tb: tb}
	d := &storage.DailyChallenge{ID: 1, ChatID: chat, MsgID: sql.NullInt64{Int64: 77, Valid: true}}

	// First finisher sets benchmark -> silent banner.
	runs1 := []storage.DailyRun{
		{PlayerID: 1, PlayerName: "Саша", Status: "finished", DurationSecs: 228},
	}
	b.postDailyLeaderPulse(d, runs1, 1, 228)

	// Slower second finisher -> no banner.
	runs2 := append(runs1, storage.DailyRun{
		PlayerID: 2, PlayerName: "Вова", Status: "finished", DurationSecs: 260,
	})
	b.postDailyLeaderPulse(d, runs2, 2, 260)

	// Faster third finisher beats leader -> silent banner.
	runs3 := append(runs2, storage.DailyRun{
		PlayerID: 3, PlayerName: "Дима", Status: "finished", DurationSecs: 202,
	})
	b.postDailyLeaderPulse(d, runs3, 3, 202)

	mu.Lock()
	got := append([]map[string]any(nil), sent...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("expected 2 daily leader pulses, got %d: %+v", len(got), got)
	}
	if txt := got[0]["text"].(string); !strings.Contains(txt, "<b>Саша</b> задаёт планку <b>3:48</b>") {
		t.Errorf("first daily pulse = %q", txt)
	}
	if txt := got[1]["text"].(string); !strings.Contains(txt, "<b>Дима</b> выходит в лидеры с <b>3:22</b>") {
		t.Errorf("second daily pulse = %q", txt)
	}
}

func TestReactToResultPhotoFinishAndToggle(t *testing.T) {
	const chat = int64(-9303)
	var (
		mu        sync.Mutex
		reactions []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/setMessageReaction") {
			var payload struct {
				Reaction []struct {
					Emoji string `json:"emoji"`
				} `json:"reaction"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if len(payload.Reaction) > 0 {
				mu.Lock()
				reactions = append(reactions, payload.Reaction[0].Emoji)
				mu.Unlock()
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer srv.Close()

	tb, err := tele.NewBot(tele.Settings{Token: "1:test", URL: srv.URL, Offline: true})
	if err != nil {
		t.Fatalf("tele.NewBot: %v", err)
	}
	st := openTempStore(t)
	_ = st.EnsureChat(chat, 1)
	se, _ := st.ActiveSeason(chat)
	vova, _, _ := st.RegisterPlayer(chat, 1, "Вова")
	dima, _, _ := st.RegisterPlayer(chat, 2, "Дима")
	b := &Bot{st: st, tb: tb}

	// Game 1: photo-finish (3s gap, first game so no prior PB) -> 😱.
	g1 := testRecordTimedGame(t, st, chat, se.ID, "medium", "", false, []struct {
		id  int64
		sec int64
	}{{vova.ID, 200}, {dima.ID, 203}})
	game1, _ := st.GameByID(g1)
	b.reactToResult(game1, &tele.Message{ID: 801})

	// Game 2: personal best & chat record (180s < 200s) -> ⚡.
	g2 := testRecordTimedGame(t, st, chat, se.ID, "medium", "", false, []struct {
		id  int64
		sec int64
	}{{vova.ID, 180}, {dima.ID, 240}})
	game2, _ := st.GameByID(g2)
	b.reactToResult(game2, &tele.Message{ID: 802})

	// Game 3: 3-win streak (no PB, no photo-finish) -> 🔥.
	g3 := testRecordTimedGame(t, st, chat, se.ID, "medium", "", false, []struct {
		id  int64
		sec int64
	}{{vova.ID, 220}, {dima.ID, 260}})
	game3, _ := st.GameByID(g3)
	b.reactToResult(game3, &tele.Message{ID: 803})

	// Disabled featPulse -> no reaction.
	_ = st.SetFeature(chat, featPulse, false)
	b.reactToResult(game3, &tele.Message{ID: 804})

	mu.Lock()
	got := append([]string(nil), reactions...)
	mu.Unlock()
	want := []string{"😱", "⚡", "🔥"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("reactions = %v, want %v", got, want)
	}
}
