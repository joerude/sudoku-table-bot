package bot

import (
	"strings"
	"testing"

	"github.com/joerude/sudoku-bot-telegram/internal/domain"
	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

func TestDramaDetailRoundTrip(t *testing.T) {
	d := domain.RaceDrama{Kind: domain.DramaComeback, PlayerID: 5, Value: 12}
	raw := dramaDetail(d)
	k, v, ok := parseDramaDetail(raw)
	if !ok || k != domain.DramaComeback || v != 12 {
		t.Fatalf("parseDramaDetail(%q) = (%q, %d, %v)", raw, k, v, ok)
	}
	for _, bad := range []string{"", "comeback", "comeback:0", "comeback:-2", ":5"} {
		if _, _, ok := parseDramaDetail(bad); ok {
			t.Errorf("parseDramaDetail(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestDramaLinesFormattingAndNoLongDash(t *testing.T) {
	cases := []struct {
		kind, name string
		value      int
		wantHTML   string
		wantPlain  string
	}{
		{domain.DramaComeback, "<b>Али</b>", 14, "Камбэк: <b>&lt;b&gt;Али&lt;/b&gt;</b> · -14 клеток", "Камбэк: <b>Али</b> (-14 клеток)"},
		{domain.DramaSwings, "", 3, "Качели: лидер менялся 3 раза", "Качели: 3 смены лидера"},
		{domain.DramaSprint, "Боб", 16, "Рывок: <b>Боб</b> · +16 клеток за минуту", "Рывок: Боб (+16 клеток/мин)"},
		{domain.DramaClean, "Дима", 54, "Чистое решение без ошибок: <b>Дима</b>", "Без ошибок: Дима"},
	}
	for _, tc := range cases {
		html := dramaLine(tc.kind, tc.name, tc.value)
		plain := dramaPlain(tc.kind, tc.name, tc.value)
		if !strings.Contains(html, tc.wantHTML) {
			t.Errorf("%s html = %q, want %q", tc.kind, html, tc.wantHTML)
		}
		if !strings.Contains(plain, tc.wantPlain) {
			t.Errorf("%s plain = %q, want %q", tc.kind, plain, tc.wantPlain)
		}
		if strings.ContainsAny(html+plain, "—–!") {
			t.Errorf("%s must not contain long dashes or exclamation marks: %q / %q", tc.kind, html, plain)
		}
	}
}

func TestDramaFooterReadsLoggedEventAndRespectsToggle(t *testing.T) {
	st := openTempStore(t)
	const chat = int64(-7901)
	st.EnsureChat(chat, 1)
	season, _ := st.ActiveSeason(chat)
	alice, _, _ := st.RegisterPlayer(chat, 101, "Алиса")
	gid, _ := st.CreatePendingGame(chat, season.ID, 101, "medium", "hardcore")
	b := &Bot{st: st}
	g := &storage.Game{ID: gid, ChatID: chat}

	if got := b.dramaFooter(g); got != "" {
		t.Fatalf("no event yet must give empty footer, got %q", got)
	}
	st.LogEvent(storage.Event{ChatID: chat, GameID: gid, PlayerID: alice.ID, Kind: evDramaShown, Detail: "comeback:11"})
	if got := b.dramaFooter(g); !strings.Contains(got, "Камбэк") || !strings.Contains(got, "Алиса") {
		t.Errorf("dramaFooter = %q", got)
	}
	if got := b.dramaHighlight(g); !strings.Contains(got, "Камбэк: Алиса") {
		t.Errorf("dramaHighlight = %q", got)
	}
	st.SetFeature(chat, featDrama, false)
	if got := b.dramaFooter(g); got != "" {
		t.Errorf("switched off must give empty footer, got %q", got)
	}
}

func TestStreakBreakerLine(t *testing.T) {
	got := streakBreakerLine("Боб", "Алиса", 4)
	if !strings.Contains(got, "Стоп-кран: <b>Боб</b> · прервана серия <b>Алиса</b> (4 победы)") {
		t.Errorf("streakBreakerLine = %q", got)
	}
	if strings.ContainsAny(got, "—–!") {
		t.Errorf("no long dash or exclamation: %q", got)
	}
}
