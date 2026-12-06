package bot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

func TestEmbeddedDuelAudioAssets(t *testing.T) {
	if len(duelGongM4A) < 1000 {
		t.Errorf("duelGongM4A too small: %d bytes", len(duelGongM4A))
	}
	if len(duelFanfareM4A) < 1000 {
		t.Errorf("duelFanfareM4A too small: %d bytes", len(duelFanfareM4A))
	}
}

func TestIsDuelAudioCaption(t *testing.T) {
	for _, yes := range []string{"/duel audio", "/duel@mybot sound", "  /DUEL звук  "} {
		if !isDuelAudioCaption(yes) {
			t.Errorf("isDuelAudioCaption(%q) = false, want true", yes)
		}
	}
	for _, no := range []string{"/duel", "/duel bo3", "/phrase audio", "hi"} {
		if isDuelAudioCaption(no) {
			t.Errorf("isDuelAudioCaption(%q) = true, want false", no)
		}
	}
}

func TestDuelBeltFooterAndBeltChangeEffects(t *testing.T) {
	const chat = int64(-9401)
	var (
		mu      sync.Mutex
		methods []string
		texts   []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.URL.Path)
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if txt, ok := payload["text"].(string); ok {
				mu.Lock()
				texts = append(texts, txt)
				mu.Unlock()
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":444,"chat":{"id":-9401,"type":"group"}}}`))
	}))
	defer srv.Close()

	tb, err := tele.NewBot(tele.Settings{Token: "1:test", URL: srv.URL, Offline: true})
	if err != nil {
		t.Fatalf("tele.NewBot: %v", err)
	}
	st := openTempStore(t)
	_ = st.EnsureChat(chat, 1)
	se, _ := st.ActiveSeason(chat)
	vova, _, _ := st.RegisterPlayer(chat, 201, "Вова")
	dima, _, _ := st.RegisterPlayer(chat, 202, "Дима")
	b := &Bot{st: st, tb: tb}

	// Duel 1: Вова claims vacant belt.
	d1 := testRecordTimedGame(t, st, chat, se.ID, "medium", "", true, []struct {
		id  int64
		sec int64
	}{{vova.ID, 190}, {dima.ID, 210}})
	g1, _ := st.GameByID(d1)
	if foot := b.duelBeltFooter(g1); !strings.Contains(foot, "<b>Вова</b> забирает первый Пояс дуэлей") {
		t.Errorf("d1 belt footer = %q", foot)
	}

	// Duel 2: Вова defends belt (#1).
	d2 := testRecordTimedGame(t, st, chat, se.ID, "medium", "", true, []struct {
		id  int64
		sec int64
	}{{vova.ID, 185}, {dima.ID, 200}})
	g2, _ := st.GameByID(d2)
	if foot := b.duelBeltFooter(g2); !strings.Contains(foot, "<b>Вова</b> защищает Пояс дуэлей (защит: 1)") {
		t.Errorf("d2 belt footer = %q", foot)
	}

	// Duel 3: Дима beats Вова -> belt changes hands, pings Вова, plays fanfare!
	d3 := testRecordTimedGame(t, st, chat, se.ID, "medium", "", true, []struct {
		id  int64
		sec int64
	}{{dima.ID, 175}, {vova.ID, 195}})
	g3, _ := st.GameByID(d3)
	if foot := b.duelBeltFooter(g3); !strings.Contains(foot, "Новый чемпион дуэлей: Дима") {
		t.Errorf("d3 belt footer = %q", foot)
	}
	b.postDuelBeltEffects(g3, &tele.Message{ID: 123})
	b.postDuelBeltEffects(g3, &tele.Message{ID: 123}) // deduped

	mu.Lock()
	gotMethods := append([]string(nil), methods...)
	gotTexts := append([]string(nil), texts...)
	mu.Unlock()

	hasSendAudio := false
	for _, m := range gotMethods {
		if strings.HasSuffix(m, "/sendAudio") {
			hasSendAudio = true
		}
	}
	if !hasSendAudio {
		t.Errorf("expected belt-change fanfare /sendAudio, got methods %v", gotMethods)
	}
	if len(gotTexts) != 1 || !strings.Contains(gotTexts[0], `tg://user?id=201`) || !strings.Contains(gotTexts[0], "Пояс дуэлей сменил владельца") {
		t.Errorf("belt change alert texts = %v", gotTexts)
	}
	if strings.ContainsAny(gotTexts[0], "!—–") {
		t.Errorf("forbidden punctuation in alert: %q", gotTexts[0])
	}
}

func TestPostDuelPosterAndGong(t *testing.T) {
	const chat = int64(-9402)
	var (
		mu      sync.Mutex
		methods []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":445,"chat":{"id":-9402,"type":"group"},"photo":[{"file_id":"p1"}],"audio":{"file_id":"a1"}}}`))
	}))
	defer srv.Close()

	tb, err := tele.NewBot(tele.Settings{Token: "1:test", URL: srv.URL, Offline: true})
	if err != nil {
		t.Fatalf("tele.NewBot: %v", err)
	}
	st := openTempStore(t)
	_ = st.EnsureChat(chat, 1)
	vova, _, _ := st.RegisterPlayer(chat, 1, "Вова")
	dima, _, _ := st.RegisterPlayer(chat, 2, "Дима")
	b := &Bot{st: st, tb: tb}

	b.postDuelPoster(chat, vova, dima, "medium", 1, "QWER", 1040, 1010, 18, 22, &tele.Message{ID: 55})
	b.postDuelGong(chat, vova.Name, dima.Name, &tele.Message{ID: 55})

	mu.Lock()
	got := append([]string(nil), methods...)
	mu.Unlock()
	hasPhoto, hasAudio := false, false
	for _, m := range got {
		if strings.HasSuffix(m, "/sendPhoto") {
			hasPhoto = true
		}
		if strings.HasSuffix(m, "/sendAudio") {
			hasAudio = true
		}
	}
	if !hasPhoto || !hasAudio {
		t.Errorf("expected both /sendPhoto and /sendAudio, got %v", got)
	}
}

func TestQuickDuelButtonEnrichedPickerAndDrought(t *testing.T) {
	st := openTempStore(t)
	const chat = int64(-9403)
	_ = st.EnsureChat(chat, 1)
	se, _ := st.ActiveSeason(chat)
	vova, _, _ := st.RegisterPlayer(chat, 1, "Вова")
	dima, _, _ := st.RegisterPlayer(chat, 2, "Дима")
	sasha, _, _ := st.RegisterPlayer(chat, 3, "Саша")
	b := &Bot{st: st}

	// Close 3-player game (12s gap between 1st and 2nd) -> unlocks 1-tap 1v1 button.
	gClose := testRecordTimedGame(t, st, chat, se.ID, "medium", "", false, []struct {
		id  int64
		sec int64
	}{{vova.ID, 200}, {dima.ID, 212}, {sasha.ID, 290}})
	gameClose, _ := st.GameByID(gClose)
	btn, ok := b.quickDuelButton(gameClose)
	if !ok || btn.Unique != cbQuickDuel || !strings.Contains(btn.Text, "⚔️ 1v1: Вова vs Дима") {
		t.Fatalf("close game quickDuelButton = (%+v, %v)", btn, ok)
	}

	// Blowout 3-player game (70s gap) -> no 1v1 button.
	gWide := testRecordTimedGame(t, st, chat, se.ID, "medium", "", false, []struct {
		id  int64
		sec int64
	}{{vova.ID, 200}, {dima.ID, 270}, {sasha.ID, 310}})
	gameWide, _ := st.GameByID(gWide)
	if _, ok := b.quickDuelButton(gameWide); ok {
		t.Errorf("wide 3-player game must not offer quick 1v1 button")
	}

	// Record an old duel (10 days ago) won by Дима -> Дима holds belt, enriched picker shows H2H + 🥋, drought line fires!
	oldTS := time.Now().UTC().Add(-10 * 24 * time.Hour).Format("2006-01-02 15:04:05")
	testRecordTimedGame(t, st, chat, se.ID, "medium", oldTS, true, []struct {
		id  int64
		sec int64
	}{{dima.ID, 190}, {vova.ID, 210}})

	kb := b.duelPickKeyboardEnriched(chat, vova.ID, "medium", []storage.Player{*dima, *sasha}, 1, 0)
	if len(kb.InlineKeyboard) < 3 {
		t.Fatalf("enriched picker rows = %d", len(kb.InlineKeyboard))
	}
	dimaBtn := kb.InlineKeyboard[0][0].Text
	if !strings.Contains(dimaBtn, "Дима") || !strings.Contains(dimaBtn, "(2:1)") || !strings.Contains(dimaBtn, "🥋") {
		t.Errorf("enriched Дима button = %q, want H2H (2:1) and 🥋", dimaBtn)
	}

	drought := b.duelDroughtLine(chat, time.Now())
	if !strings.Contains(drought, "Без дуэлей уже 10 дней") || !strings.Contains(drought, "<b>Дима</b>") {
		t.Errorf("duelDroughtLine = %q", drought)
	}
	if strings.ContainsAny(drought, "!—–") {
		t.Errorf("forbidden punctuation in drought line: %q", drought)
	}
}
