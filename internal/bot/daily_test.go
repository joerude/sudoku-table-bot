package bot

import (
	"strings"
	"testing"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

func TestDailyCardTextOpenAndClosed(t *testing.T) {
	d := &storage.DailyChallenge{ID: 1, Day: "2026-12-06", Difficulty: "medium", Status: "open"}
	empty := dailyCardText(d, nil)
	if !strings.Contains(empty, "🎯 <b>Доска дня</b> · Medium · 6 декабря") || !strings.Contains(empty, "итоги в 22:00") {
		t.Errorf("empty daily card:\n%s", empty)
	}
	runs := []storage.DailyRun{
		{PlayerName: "Али", Status: "finished", DurationSecs: 165},
		{PlayerName: "Боб", Status: "playing"},
	}
	mid := dailyCardText(d, runs)
	for _, want := range []string{"🥇", "Али", "2:45", "⏳ Решают: Боб"} {
		if !strings.Contains(mid, want) {
			t.Errorf("mid daily card missing %q:\n%s", want, mid)
		}
	}
	d.Status = "closed"
	closed := dailyCardText(d, runs)
	for _, want := range []string{"🏆 <b>Итоги доски дня</b>", "👑 Чемпион дня: <b>Али</b> · 2:45"} {
		if !strings.Contains(closed, want) {
			t.Errorf("closed daily card missing %q:\n%s", want, closed)
		}
	}
	if strings.ContainsAny(empty+mid+closed, "—–!") {
		t.Errorf("daily text must not contain long dashes or exclamation marks")
	}
}
