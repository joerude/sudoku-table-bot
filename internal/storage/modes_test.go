package storage

import (
	"path/filepath"
	"testing"
)

func openModesStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestDailyChallengeLifecycle(t *testing.T) {
	st := openModesStore(t)
	const chat = int64(-8001)
	st.EnsureChat(chat, 1)
	a, _, _ := st.RegisterPlayer(chat, 1, "Али")
	b, _, _ := st.RegisterPlayer(chat, 2, "Боб")

	d, created, err := st.GetOrCreateDaily(chat, "2026-12-06", "medium", "hardcore")
	if err != nil || !created || d == nil {
		t.Fatalf("GetOrCreateDaily = (%+v, %v, %v)", d, created, err)
	}
	if _, created2, err := st.GetOrCreateDaily(chat, "2026-12-06", "hard", "hardcore"); err != nil || created2 {
		t.Fatalf("second GetOrCreateDaily must return existing, created=%v err=%v", created2, err)
	}
	rA, ok, err := st.StartDailyRun(d.ID, a.ID, "AAAA")
	if err != nil || !ok || rA.UsdokuCode != "AAAA" {
		t.Fatalf("StartDailyRun A = (%+v, %v, %v)", rA, ok, err)
	}
	rB, ok, err := st.StartDailyRun(d.ID, b.ID, "BBBB")
	if err != nil || !ok {
		t.Fatalf("StartDailyRun B = (%+v, %v, %v)", rB, ok, err)
	}
	if fin, err := st.FinishDailyRun(rB.ID, 150); err != nil || !fin {
		t.Fatalf("FinishDailyRun B = (%v, %v)", fin, err)
	}
	if fin, err := st.FinishDailyRun(rA.ID, 210); err != nil || !fin {
		t.Fatalf("FinishDailyRun A = (%v, %v)", fin, err)
	}
	runs, err := st.DailyRuns(d.ID)
	if err != nil || len(runs) != 2 || runs[0].PlayerID != b.ID || runs[0].DurationSecs != 150 {
		t.Fatalf("DailyRuns sorted = %+v, err=%v", runs, err)
	}
	if closed, err := st.CloseDaily(d.ID); err != nil || !closed {
		t.Fatalf("CloseDaily = (%v, %v)", closed, err)
	}
	if closed2, _ := st.CloseDaily(d.ID); closed2 {
		t.Errorf("second CloseDaily must return false")
	}
}

func TestKothRotationAndDefenses(t *testing.T) {
	st := openModesStore(t)
	const chat = int64(-8002)
	st.EnsureChat(chat, 1)
	a, _, _ := st.RegisterPlayer(chat, 1, "Али")
	b, _, _ := st.RegisterPlayer(chat, 2, "Боб")
	c, _, _ := st.RegisterPlayer(chat, 3, "Дима")

	kid, err := st.CreateKoth(chat, "medium", a.ID, []int64{b.ID, c.ID})
	if err != nil {
		t.Fatal(err)
	}
	// Bout 1: Ali defends against Bob -> queue becomes [Dima, Bob], defenses=1.
	k, err := st.AdvanceKoth(kid, a.ID, b.ID)
	if err != nil || k.KingID != a.ID || k.Defenses != 1 || k.BestReign != 1 || len(k.Queue) != 2 || k.Queue[0] != c.ID || k.Queue[1] != b.ID {
		t.Fatalf("after bout 1: %+v err=%v", k, err)
	}
	// Bout 2: Dima dethrones Ali -> king=Dima, defenses=1, queue=[Bob, Ali].
	k, err = st.AdvanceKoth(kid, c.ID, a.ID)
	if err != nil || k.KingID != c.ID || k.Defenses != 1 || k.Queue[0] != b.ID || k.Queue[1] != a.ID {
		t.Fatalf("after bout 2: %+v err=%v", k, err)
	}
	// Bout 3: Dima defends against Bob -> defenses=2, bestKing=Dima, bestReign=2.
	k, err = st.AdvanceKoth(kid, c.ID, b.ID)
	if err != nil || k.KingID != c.ID || k.Defenses != 2 || k.BestKingID != c.ID || k.BestReign != 2 {
		t.Fatalf("after bout 3: %+v err=%v", k, err)
	}
}

func TestTournamentSettleAndStandings(t *testing.T) {
	st := openModesStore(t)
	const chat = int64(-8003)
	st.EnsureChat(chat, 1)
	season, _ := st.ActiveSeason(chat)
	a, _, _ := st.RegisterPlayer(chat, 1, "Али")
	b, _, _ := st.RegisterPlayer(chat, 2, "Боб")

	tid, err := st.CreateTournament(chat, "ladder", []string{"easy", "medium", "hard"})
	if err != nil {
		t.Fatal(err)
	}
	play := func(diff string, first, second int64) int64 {
		gid, _ := st.CreatePendingGame(chat, season.ID, 1, diff, "hardcore")
		st.SetGameTourney(gid, tid)
		st.AddPick(gid, first)
		st.AddPick(gid, second)
		st.FinalizeGame(gid, season.PointsTable)
		return gid
	}
	play("easy", a.ID, b.ID)
	play("medium", b.ID, a.ID)
	tr, done, stand, err := st.SettleTournament(tid)
	if err != nil || tr.Status != "active" || done != 2 || len(stand) != 2 {
		t.Fatalf("mid tourney = (%+v, done=%d, stand=%+v, err=%v)", tr, done, stand, err)
	}
	play("hard", a.ID, b.ID)
	tr, done, stand, err = st.SettleTournament(tid)
	if err != nil || tr.Status != "done" || done != 3 || !tr.WinnerID.Valid || tr.WinnerID.Int64 != a.ID {
		t.Fatalf("final tourney = (%+v, done=%d, stand=%+v, err=%v)", tr, done, stand, err)
	}
}
