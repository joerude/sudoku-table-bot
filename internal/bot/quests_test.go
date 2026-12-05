package bot

import (
	"strings"
	"testing"
	"time"

	"github.com/joerude/sudoku-bot-telegram/internal/domain"
	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

func TestQuestsTextRendering(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, loc)
	resetAt := time.Date(2026, 12, 7, 0, 0, 0, 0, loc)
	qs := []domain.QuestProgress{
		{Key: domain.QuestCleanBoards, Title: "Чистая серия", Description: "3 сезонные доски без брошенных", Cur: 3, Target: 3, Done: true},
		{Key: domain.QuestHardDiff, Title: "Уровень выше", Description: "1 партия на Hard или Extreme", Cur: 0, Target: 1, Done: false},
		{Key: domain.QuestDuels, Title: "Дуэльный вечер", Description: "сыграть 2 дуэли", Cur: 1, Target: 2, Done: false},
	}
	got := questsText(qs, now, resetAt, loc, true)
	for _, want := range []string{
		"🎯 <b>Вызовы недели</b>",
		"✅ <b>Чистая серия</b> · 3/3",
		"▫️ <b>Дуэльный вечер</b>",
		"Выполнено: <b>1</b> из 3",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("questsText missing %q:\n%s", want, got)
		}
	}
	if strings.ContainsAny(got, "—–!") {
		t.Errorf("no long dash or exclamation:\n%s", got)
	}

	off := questsText(nil, now, resetAt, loc, false)
	if !strings.Contains(off, "/settings quests on") {
		t.Errorf("disabled text: %q", off)
	}
}

func TestQuestFooterDeduplicatesAnnouncements(t *testing.T) {
	st := openTempStore(t)
	const chat = int64(-7921)
	st.EnsureChat(chat, 1)
	season, _ := st.ActiveSeason(chat)
	a, _, _ := st.RegisterPlayer(chat, 1, "Алиса")
	bPl, _, _ := st.RegisterPlayer(chat, 2, "Боб")
	b := &Bot{st: st}

	// Play enough games right now to satisfy whichever quests are active this week
	// (3 clean hardcore hard games + 2 duels with close finish).
	var lastGameID int64
	for i := 0; i < 3; i++ {
		gid, _ := st.CreatePendingGame(chat, season.ID, 1, "hard", "hardcore")
		st.AddPickTimed(gid, a.ID, 180)
		st.AddPickTimed(gid, bPl.ID, 195)
		st.FinalizeGame(gid, season.PointsTable)
		lastGameID = gid
	}
	for i := 0; i < 2; i++ {
		gid, _ := st.CreatePendingGame(chat, season.ID, 1, "hard", "hardcore")
		st.SetDuelTarget(gid, bPl.ID)
		st.AddPickTimed(gid, a.ID, 180)
		st.AddPickTimed(gid, bPl.ID, 190)
		st.FinalizeGame(gid, season.PointsTable)
		lastGameID = gid
	}

	g := &storage.Game{ID: lastGameID, ChatID: chat}
	first := b.questFooter(g)
	if first == "" || !strings.Contains(first, "🎯 Вызов недели:") {
		t.Fatalf("first questFooter should announce completed quests, got %q", first)
	}
	// Second call (e.g. redraw after edit) must not repeat the same announcements.
	if second := b.questFooter(g); second != "" {
		t.Errorf("second questFooter must be deduplicated, got %q", second)
	}
	// Digest summary line reflects completed quests.
	if dig := b.weekQuestsDigestLine(chat, time.Now()); !strings.Contains(dig, "Вызовы недели") {
		t.Errorf("weekQuestsDigestLine = %q", dig)
	}
}
