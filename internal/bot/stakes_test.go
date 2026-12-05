package bot

import (
	"strings"
	"testing"
)

func TestPreGameStakesPrioritiesAndToggle(t *testing.T) {
	st := openTempStore(t)
	const chat = int64(-7911)
	st.EnsureChat(chat, 1)
	season, _ := st.ActiveSeason(chat)
	st.UpdateSeasonTarget(season.ID, 9) // 3 wins to close
	a, _, _ := st.RegisterPlayer(chat, 1, "Алиса")
	bPl, _, _ := st.RegisterPlayer(chat, 2, "Боб")
	b := &Bot{st: st}

	record := func(winner, loser int64) {
		gid, _ := st.CreatePendingGame(chat, season.ID, 1, "medium", "hardcore")
		st.AddPick(gid, winner)
		st.AddPick(gid, loser)
		st.FinalizeGame(gid, season.PointsTable)
	}

	// Empty season: nothing at stake yet.
	if got := b.preGameStakes(chat, false); got != "" {
		t.Fatalf("empty season stakes = %q, want empty", got)
	}

	// Alice wins twice: 6/9 (1 win from closing season -> priority 1 "close").
	record(a.ID, bPl.ID)
	record(a.ID, bPl.ID)
	line, kind := b.computePreGameStakes(chat)
	if kind != "close" || !strings.Contains(line, "закрывает сезон (6/9)") {
		t.Errorf("near season close: got (%q, %q)", kind, line)
	}

	// Raise target so season close is far; raise Alice to 3 wins in a row -> streak or crown!
	st.UpdateSeasonTarget(season.ID, 100)
	record(a.ID, bPl.ID)
	line, kind = b.computePreGameStakes(chat)
	if kind != "crown" && kind != "streak" {
		t.Errorf("after 3-win streak: got (%q, %q), want crown or streak", kind, line)
	}
	if strings.ContainsAny(line, "—–!") {
		t.Errorf("no long dashes or exclamation: %q", line)
	}

	// Switched off -> empty.
	st.SetFeature(chat, featStakes, false)
	if got := b.preGameStakes(chat, true); got != "" {
		t.Errorf("disabled stakes must return empty, got %q", got)
	}
}
