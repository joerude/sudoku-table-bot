package bot

import (
	"database/sql"
	"strings"
	"testing"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

func TestKothTextsNoLongDash(t *testing.T) {
	king := storage.Player{ID: 1, Name: "Али", TgID: sql.NullInt64{Int64: 11, Valid: true}}
	chal := storage.Player{ID: 2, Name: "Боб", TgID: sql.NullInt64{Int64: 12, Valid: true}}
	deck := storage.Player{ID: 3, Name: "Дима"}

	bout := kothBoutText(2, "medium", king, chal, 1, &deck, "QWER")
	for _, want := range []string{"👑 <b>Царь горы</b> · бой 2 · Medium", "защит: 1", "Ждёт очереди: Дима", "https://www.usdoku.com/QWER"} {
		if !strings.Contains(bout, want) {
			t.Errorf("kothBoutText missing %q:\n%s", want, bout)
		}
	}
	k := &storage.KothSession{ID: 1, Difficulty: "medium", KingID: 1, Queue: []int64{3, 2}, Defenses: 2, Status: "active"}
	names := map[int64]string{1: "Али", 2: "Боб", 3: "Дима"}
	rows := []storage.ResultRow{{PlayerID: 1, Name: "Али", Rank: 1, Duration: 180}, {PlayerID: 2, Name: "Боб", Rank: 2}}
	res := kothResultText(k, 1, rows, duelNo{All: 5}, 0, "", names)
	for _, want := range []string{"Трон удержан: <b>Али</b> (защит подряд: 2)", "Следующий бой: <b>Али</b> vs <b>Дима</b>"} {
		if !strings.Contains(res, want) {
			t.Errorf("kothResultText missing %q:\n%s", want, res)
		}
	}
	if strings.ContainsAny(bout+res, "—–!") {
		t.Errorf("koth text must not contain long dashes or exclamation marks")
	}
}

func TestKothAndDailyDiffKeyboards(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kb     *tele.ReplyMarkup
		unique string
	}{
		{"koth", kothDiffKeyboard(), cbKothDiff},
		{"daily", dailyDiffKeyboard(), cbDailyDiff},
	} {
		seen := map[string]bool{}
		hasBack := false
		for _, row := range tc.kb.InlineKeyboard {
			for _, btn := range row {
				if btn.Unique == tc.unique {
					seen[btn.Data] = true
				}
				if btn.Unique == cbPlayBack {
					hasBack = true
				}
			}
		}
		for _, want := range []string{"easy", "medium", "hard", "extreme", "random"} {
			if !seen[want] {
				t.Errorf("%s picker missing difficulty %q", tc.name, want)
			}
		}
		if !hasBack {
			t.Errorf("%s picker missing back button", tc.name)
		}
	}
}
