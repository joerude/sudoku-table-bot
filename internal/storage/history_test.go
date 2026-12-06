package storage

import (
	"testing"
)

func TestHistoryStorageQueries(t *testing.T) {
	st := openModesStore(t)
	const chat = int64(-9101)
	if err := st.EnsureChat(chat, 1); err != nil {
		t.Fatal(err)
	}
	se, _ := st.ActiveSeason(chat)
	a, _, _ := st.RegisterPlayer(chat, 1, "Вова")
	b, _, _ := st.RegisterPlayer(chat, 2, "Дима")

	finishTimed := func(diff, completedAt string, wID, lID int64, wSec, lSec int64, duel bool) int64 {
		t.Helper()
		gid, err := st.CreatePendingGame(chat, se.ID, 1, diff, "hardcore")
		if err != nil {
			t.Fatal(err)
		}
		if duel {
			_ = st.SetDuelTarget(gid, lID)
		}
		_ = st.AddPickTimed(gid, wID, wSec)
		if lSec > 0 {
			_ = st.AddPickTimed(gid, lID, lSec)
		} else {
			_ = st.AddDNF(gid, lID)
		}
		if err := st.FinalizeGame(gid, se.PointsTable); err != nil {
			t.Fatal(err)
		}
		if _, err := st.db.Exec(`UPDATE games SET completed_at=? WHERE id=?`, completedAt, gid); err != nil {
			t.Fatal(err)
		}
		return gid
	}

	g1 := finishTimed("medium", "2026-10-01 15:00:00", a.ID, b.ID, 200, 240, false)
	g2 := finishTimed("medium", "2026-10-15 15:00:00", b.ID, a.ID, 185, 210, false)
	g3 := finishTimed("medium", "2026-10-20 15:00:00", a.ID, b.ID, 195, 0, true)

	// ChatBestSecsBefore: before g2 -> g1 (Вова 200s); before g3 -> g2 (Дима 185s).
	rec1, err := st.ChatBestSecsBefore(chat, "medium", g2)
	if err != nil || rec1 == nil || rec1.PlayerID != a.ID || rec1.Duration != 200 {
		t.Fatalf("ChatBestSecsBefore(g2) = %+v, %v", rec1, err)
	}
	rec2, err := st.ChatBestSecsBefore(chat, "medium", g3)
	if err != nil || rec2 == nil || rec2.PlayerID != b.ID || rec2.Duration != 185 {
		t.Fatalf("ChatBestSecsBefore(g3) = %+v, %v", rec2, err)
	}
	if recNone, err := st.ChatBestSecsBefore(chat, "hard", g3); err != nil || recNone != nil {
		t.Errorf("ChatBestSecsBefore(hard) = %+v, %v; want nil", recNone, err)
	}

	// CompletedSeasonalWinnersSince excludes duel g3.
	winners, err := st.CompletedSeasonalWinnersSince(chat, "2026-10-01 00:00:00")
	if err != nil || len(winners) != 2 {
		t.Fatalf("CompletedSeasonalWinnersSince = %+v, %v; want 2 seasonal", winners, err)
	}
	if winners[0].PlayerID != b.ID || winners[1].PlayerID != a.ID {
		t.Errorf("winners order = %+v", winners)
	}

	// PairHistory includes both seasonal and duel games, newest first.
	pair, err := st.PairHistory(chat, a.ID, b.ID)
	if err != nil || len(pair) != 3 {
		t.Fatalf("PairHistory = %+v, %v; want 3", pair, err)
	}
	if pair[0].GameID != g3 || pair[0].WinnerID != a.ID || pair[1].GameID != g2 || pair[1].WinnerID != b.ID {
		t.Errorf("PairHistory order = %+v", pair)
	}
	_ = g1

	// DifficultyLeaders counts seasonal games at medium.
	leaders, err := st.DifficultyLeaders(chat, "medium")
	if err != nil || len(leaders) != 2 {
		t.Fatalf("DifficultyLeaders = %+v, %v; want 2", leaders, err)
	}
	if leaders[0].Games != 2 || leaders[0].Wins != 1 {
		t.Errorf("DifficultyLeaders[0] = %+v", leaders[0])
	}

	// GamesForRatingBefore stops before cutoff.
	before, err := st.GamesForRatingBefore(chat, "2026-10-16 00:00:00")
	if err != nil || len(before) != 2 {
		t.Fatalf("GamesForRatingBefore = %d games, %v; want 2", len(before), err)
	}
}

func TestRecordsBoardMetadata(t *testing.T) {
	st := openModesStore(t)
	const chat = int64(-9102)
	if err := st.EnsureChat(chat, 1); err != nil {
		t.Fatal(err)
	}
	se, _ := st.ActiveSeason(chat)
	a, _, _ := st.RegisterPlayer(chat, 1, "Вова")
	b, _, _ := st.RegisterPlayer(chat, 2, "Дима")
	c, _, _ := st.RegisterPlayer(chat, 3, "Саша")

	// Group game on easy: 3 players, code EASY, 95s.
	g1, _ := st.CreatePendingGame(chat, se.ID, 1, "easy", "hardcore")
	_ = st.SetUsdokuCode(g1, "EASY")
	_ = st.AddPickTimed(g1, a.ID, 95)
	_ = st.AddPickTimed(g1, b.ID, 110)
	_ = st.AddPickTimed(g1, c.ID, 130)
	_ = st.FinalizeGame(g1, se.PointsTable)
	_ = st.SetGameCompletedAt(g1, "2026-11-01 12:00:00")

	// Group game on medium: 210s, then faster duel on medium: 175s (duel must take the record!).
	g2, _ := st.CreatePendingGame(chat, se.ID, 1, "medium", "hardcore")
	_ = st.AddPickTimed(g2, a.ID, 210)
	_ = st.AddPickTimed(g2, b.ID, 230)
	_ = st.FinalizeGame(g2, se.PointsTable)

	g3, _ := st.CreatePendingGame(chat, se.ID, 1, "medium", "original")
	_ = st.SetDuelTarget(g3, b.ID)
	_ = st.SetUsdokuCode(g3, "DUEL")
	_ = st.AddPickTimed(g3, b.ID, 175)
	_ = st.AddPickTimed(g3, a.ID, 190)
	_ = st.FinalizeGame(g3, se.PointsTable)
	_ = st.SetGameCompletedAt(g3, "2026-11-02 15:30:00")

	recs, err := st.RecordsBoard(chat)
	if err != nil {
		t.Fatalf("RecordsBoard: %v", err)
	}
	byDiff := map[string]RecordRow{}
	for _, r := range recs {
		byDiff[r.Difficulty] = r
	}
	easy := byDiff["easy"]
	if easy.Secs != 95 || easy.Name != "Вова" || easy.IsDuel || easy.PlayersCount != 3 ||
		easy.Mode != "hardcore" || easy.UsdokuCode != "EASY" || easy.SeasonNumber != 1 ||
		easy.CompletedAt != "2026-11-01 12:00:00" {
		t.Errorf("easy record metadata = %+v", easy)
	}
	med := byDiff["medium"]
	if med.Secs != 175 || med.Name != "Дима" || !med.IsDuel || med.PlayersCount != 2 ||
		med.Mode != "original" || med.UsdokuCode != "DUEL" || med.SeasonNumber != 1 ||
		med.CompletedAt != "2026-11-02 15:30:00" {
		t.Errorf("medium duel record metadata = %+v", med)
	}
}
