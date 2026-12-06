package bot

import (
	"strings"
	"testing"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

func TestTourneyProgressBlockAndPicker(t *testing.T) {
	tr := &storage.Tournament{ID: 1, Kind: "ladder", Rounds: []string{"easy", "medium", "hard"}, Status: "active"}
	stand := []storage.TourneyStanding{
		{PlayerID: 1, Name: "Али", Points: 6, Wins: 2, Games: 2},
		{PlayerID: 2, Name: "Боб", Points: 2, Wins: 0, Games: 2},
	}
	mid := tourneyProgressBlock(tr, 2, stand, false)
	if !strings.Contains(mid, "🏆 <b>Лесенка</b> · доска 2/3") || !strings.Contains(mid, "Али") {
		t.Errorf("mid block:\n%s", mid)
	}
	fin := tourneyProgressBlock(tr, 3, stand, true)
	for _, want := range []string{"🏆 <b>Лесенка · итог</b> (3/3)", "👑 Победитель вечера: <b>Али</b>"} {
		if !strings.Contains(fin, want) {
			t.Errorf("final block missing %q:\n%s", want, fin)
		}
	}
	if strings.ContainsAny(mid+fin, "—–!") {
		t.Errorf("tourney text must not contain long dashes or exclamation marks")
	}
	kb := tourneyPickerKeyboard()
	if len(kb.InlineKeyboard) != 4 {
		t.Errorf("picker want 3 format rows + back row, got %d", len(kb.InlineKeyboard))
	}
}
