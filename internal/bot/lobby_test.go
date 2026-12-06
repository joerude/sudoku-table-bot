package bot

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
	"github.com/joerude/sudoku-bot-telegram/internal/usdoku"
)

func TestLobbyWaitLine(t *testing.T) {
	expected := []string{"Вова", "Дима", "Саша"}
	cases := []struct {
		joined, expected []string
		want             string
	}{
		{[]string{"Вова", "Дима"}, expected, "⏳ Ждём: Саша"},
		{[]string{"Дима", "Саша", "Вова"}, expected, "✅ Все в комнате, можно стартовать"},
		{[]string{"Вова", "guest42"}, expected, "⏳ Ждём: Дима, Саша"}, // an unknown nick waits for nobody
		{nil, expected, ""}, // empty room: the card says nothing
		{[]string{"Вова"}, []string{"Вова"}, ""}, // a solo chat has no one to wait for
		{[]string{"Вова"}, []string{"Вова", "<b>"}, "⏳ Ждём: &lt;b&gt;"},
	}
	for _, tc := range cases {
		if got := lobbyWaitLine(tc.joined, tc.expected); got != tc.want {
			t.Errorf("lobbyWaitLine(%v) = %q, want %q", tc.joined, got, tc.want)
		}
	}
}

func TestLiveSectionShowsWaiting(t *testing.T) {
	s := liveSnapshot{Joined: []string{"Вова"}, Waiting: "⏳ Ждём: Дима"}
	if got, want := liveSectionText(s), "👀 В комнате: Вова\n⏳ Ждём: Дима"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestLobbyExpected(t *testing.T) {
	const chat = int64(-7801)
	st := openTempStore(t)
	if err := st.EnsureChat(chat, 1); err != nil {
		t.Fatal(err)
	}
	se, _ := st.ActiveSeason(chat)
	vova, _, _ := st.RegisterPlayer(chat, 1, "Вова")
	dima, _, _ := st.RegisterPlayer(chat, 2, "Дима")
	st.RegisterPlayer(chat, 3, "Саша")
	b := &Bot{st: st}
	expect := func(gid int64, want ...string) {
		t.Helper()
		g, err := st.GameByID(gid)
		if err != nil {
			t.Fatal(err)
		}
		got := b.lobbyExpected(g)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("game %d: expected %v, want %v", gid, got, want)
		}
	}

	plain, _ := st.CreatePendingGame(chat, se.ID, 1, "medium", "hardcore")
	expect(plain, "Вова", "Дима", "Саша")

	duel, _ := st.CreatePendingGame(chat, se.ID, 1, "medium", "hardcore")
	st.SetDuelTarget(duel, dima.ID)
	expect(duel, "Вова", "Дима")

	invite, _ := st.CreatePendingGame(chat, se.ID, 1, "medium", "hardcore")
	st.SetPostCard(invite, 100, "card", cardKindInvite)
	expect(invite, "Вова", "Дима", "Саша") // nobody pressed «Я в деле» yet
	st.ToggleRsvp(invite, vova.ID)
	st.ToggleRsvp(invite, dima.ID)
	expect(invite, "Вова", "Дима")
}

func TestLobbyAllJoined(t *testing.T) {
	expected := []string{"Вова", "Дима", "Саша"}
	if lobbyAllJoined([]string{"Вова", "Дима"}, expected) {
		t.Errorf("missing Саша must not count as all joined")
	}
	if !lobbyAllJoined([]string{"Саша", "Вова", "Дима"}, expected) {
		t.Errorf("all three present must count as all joined")
	}
	if !lobbyAllJoined([]string{"Саша", "Вова", "Дима", "guest"}, expected) {
		t.Errorf("extra guest must not prevent all joined")
	}
	if lobbyAllJoined([]string{"Вова"}, []string{"Вова"}) {
		t.Errorf("solo chat must not count as all joined")
	}
}

func TestLobbyReadyText(t *testing.T) {
	players := []storage.Player{
		{Name: "Вова", TgID: sql.NullInt64{Int64: 11, Valid: true}},
		{Name: "Дима", Username: sql.NullString{String: "dima", Valid: true}},
		{Name: "<b>Саша</b>"},
	}
	got := lobbyReadyText(players, "QWER")
	for _, want := range []string{
		"🔔 <b>Все в комнате, можно стартовать</b>",
		`<a href="tg://user?id=11">Вова</a>`,
		"@dima",
		"&lt;b&gt;Саша&lt;/b&gt;",
		"https://www.usdoku.com/QWER",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lobbyReadyText missing %q in:\n%s", want, got)
		}
	}
	if strings.ContainsAny(got, "!—–") {
		t.Errorf("no ! or long dashes in bot texts: %q", got)
	}
	if bare := lobbyReadyText(players[:2], ""); strings.Contains(bare, "usdoku.com") {
		t.Errorf("empty code must omit link: %q", bare)
	}
}

func TestLiveUpdateNotifiesLobbyReadyOnce(t *testing.T) {
	const chat = int64(-7802)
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
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":999,"chat":{"id":-7802,"type":"group"}}}`))
	}))
	defer srv.Close()

	tb, err := tele.NewBot(tele.Settings{Token: "1:test", URL: srv.URL, Offline: true})
	if err != nil {
		t.Fatalf("tele.NewBot: %v", err)
	}

	st := openTempStore(t)
	if err := st.EnsureChat(chat, 1); err != nil {
		t.Fatal(err)
	}
	se, _ := st.ActiveSeason(chat)
	vova, _, _ := st.RegisterPlayer(chat, 1, "Вова")
	dima, _, _ := st.RegisterPlayer(chat, 2, "Дима")
	sasha, _, _ := st.RegisterPlayer(chat, 3, "Саша")
	_ = st.SetNick(vova.ID, "vova_u")
	_ = st.SetNick(dima.ID, "dima_u")
	_ = st.SetNick(sasha.ID, "sasha_u")

	gid, err := st.CreatePendingGame(chat, se.ID, 1, "medium", "hardcore")
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetUsdokuCode(gid, "QWER")
	b := &Bot{st: st, tb: tb}
	b.saveCard(gid, chat, 555, "card base", "")
	defer dropLive(gid)

	// Only 2 of 3 joined: no chat ping yet.
	b.liveUpdate(gid, &usdoku.GameInfo{
		Info:    usdoku.Info{Status: "pending"},
		Players: []usdoku.Player{{Name: "vova_u"}, {Name: "dima_u"}},
	}, nil)
	mu.Lock()
	nPartial := len(sent)
	mu.Unlock()
	if nPartial != 0 {
		t.Fatalf("partial lobby sent %d messages, want 0", nPartial)
	}

	// All 3 joined: pings once, replying to the card.
	full := &usdoku.GameInfo{
		Info:    usdoku.Info{Status: "pending"},
		Players: []usdoku.Player{{Name: "vova_u"}, {Name: "dima_u"}, {Name: "sasha_u"}},
	}
	b.liveUpdate(gid, full, nil)
	b.liveUpdate(gid, full, nil) // second poll must not duplicate

	// Simulate bot restart (anchor cache cleared): persisted event prevents duplicate.
	dropLive(gid)
	b.liveUpdate(gid, full, nil)

	mu.Lock()
	got := slices.Clone(sent)
	mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("full lobby sent %d messages, want 1", len(got))
	}
	text, _ := got[0]["text"].(string)
	for _, want := range []string{"Все в комнате, можно стартовать", "tg://user?id=1", "tg://user?id=2", "tg://user?id=3", "usdoku.com/QWER"} {
		if !strings.Contains(text, want) {
			t.Errorf("ping text missing %q: %q", want, text)
		}
	}
	if replyID, _ := got[0]["reply_to_message_id"].(string); replyID != "555" {
		if num, ok := got[0]["reply_to_message_id"].(float64); !ok || int(num) != 555 {
			t.Errorf("reply_to_message_id = %#v, want 555", got[0]["reply_to_message_id"])
		}
	}

	// Already running or feature switched off: no ping.
	gid2, _ := st.CreatePendingGame(chat, se.ID, 1, "medium", "hardcore")
	b.saveCard(gid2, chat, 556, "card 2", "")
	defer dropLive(gid2)
	b.liveUpdate(gid2, &usdoku.GameInfo{
		Info:    usdoku.Info{Status: "running"},
		Players: []usdoku.Player{{Name: "vova_u"}, {Name: "dima_u"}, {Name: "sasha_u"}},
	}, nil)

	_ = st.SetFeature(chat, featLobby, false)
	b.liveUpdate(gid2, full, nil)

	mu.Lock()
	total := len(sent)
	mu.Unlock()
	if total != 1 {
		t.Errorf("running or disabled lobby sent extra messages: total=%d, want 1", total)
	}
}
