package bot

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

func callPlayer(id int64, name string) storage.Player {
	return storage.Player{ID: id, Name: name, TgID: sql.NullInt64{Int64: 100 + id, Valid: true}}
}

func TestCallText(t *testing.T) {
	votes := []storage.CallVote{
		{Player: callPlayer(1, "Anna"), Answer: "yes"},
		{Player: callPlayer(2, "Bob")},
	}
	until := time.Date(2026, 11, 30, 15, 40, 0, 0, time.UTC)
	got := callText("medium", votes, until, time.FixedZone("UTC+6", 6*3600))
	for _, want := range []string{
		"🎮 <b>Сбор на игру</b> · Medium",
		"до 21:40",
		`✅ <a href="tg://user?id=101">Anna</a>`,
		`⏳ <a href="tg://user?id=102">Bob</a>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("callText misses %q:\n%s", want, got)
		}
	}
}

func TestCallClosedTexts(t *testing.T) {
	if got := callExpiredText("hard", []storage.Player{callPlayer(2, "Bob"), callPlayer(3, "<Cid>")}); !strings.Contains(got, "Ждали: Bob, &lt;Cid&gt;") {
		t.Errorf("expired: %s", got)
	}
	if got := callDeclinedText("hard", callPlayer(2, "Bob")); !strings.Contains(got, "Bob: не сейчас · сбор закрыт") {
		t.Errorf("declined: %s", got)
	}
	votes := []storage.CallVote{{Player: callPlayer(1, "Anna"), Answer: "yes"}, {Player: callPlayer(2, "Bob"), Answer: "yes"}}
	if got := callStartedText("hard", votes); !strings.Contains(got, "✅ Anna, Bob · комната ниже") {
		t.Errorf("started: %s", got)
	}
}
