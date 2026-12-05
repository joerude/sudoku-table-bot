package domain

import (
	"testing"
	"time"
)

func TestISOWeekBounds(t *testing.T) {
	loc := time.FixedZone("BISH", 6*3600)
	// Saturday 2026-12-05 21:15+06 -> ISO week 2026-W49: Mon Nov 30 .. Mon Dec 7 local
	now := time.Date(2026, 12, 5, 21, 15, 0, 0, loc)
	start, end, year, week := ISOWeekBounds(now, loc)
	if year != 2026 || week != 49 {
		t.Fatalf("ISOWeek = (%d, %d), want (2026, 49)", year, week)
	}
	wantStart := time.Date(2026, 11, 30, 0, 0, 0, 0, loc).UTC()
	wantEnd := time.Date(2026, 12, 7, 0, 0, 0, 0, loc).UTC()
	if !start.Equal(wantStart) || !end.Equal(wantEnd) {
		t.Errorf("bounds = [%v, %v), want [%v, %v)", start, end, wantStart, wantEnd)
	}
	if WeekKey(year, week) != "2026-W49" {
		t.Errorf("WeekKey = %q", WeekKey(year, week))
	}
}

func TestWeeklyQuestsDeterministicAndRotating(t *testing.T) {
	q1 := WeeklyQuests(-100, 2026, 49)
	q1Again := WeeklyQuests(-100, 2026, 49)
	if len(q1) != 3 || q1[0].Key != q1Again[0].Key || q1[1].Key != q1Again[1].Key || q1[2].Key != q1Again[2].Key {
		t.Fatalf("quests must be deterministic: %+v vs %+v", q1, q1Again)
	}
	q2 := WeeklyQuests(-100, 2026, 50)
	if q1[0].Key == q2[0].Key && q1[1].Key == q2[1].Key && q1[2].Key == q2[2].Key {
		t.Errorf("consecutive weeks should rotate: %+v vs %+v", q1, q2)
	}
}

func TestEvaluateQuestsCountsAllCriteria(t *testing.T) {
	loc := time.UTC
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, loc)
	games := []QuestGame{
		{
			ID: 1, At: base, Difficulty: "hard", Mode: "hardcore", HardTech: true,
			Results: []TitleResult{{PlayerID: 1, Rank: 1, Secs: 200}, {PlayerID: 2, Rank: 2, Secs: 220}, {PlayerID: 3, Rank: 3, Secs: 300}},
		},
		{
			ID: 2, At: base.AddDate(0, 0, 1), Difficulty: "medium", Mode: "hardcore", HardTech: true,
			Results: []TitleResult{{PlayerID: 1, Rank: 1, Secs: 180}, {PlayerID: 2, Rank: 2, Secs: 250}, {PlayerID: 3, Rank: 3, Secs: 310}},
		},
		{
			ID: 3, At: base.AddDate(0, 0, 2), Difficulty: "medium", Mode: "original",
			Results: []TitleResult{{PlayerID: 1, Rank: 1, Secs: 190}, {PlayerID: 2, Rank: 2, Secs: 240}, {PlayerID: 3, Rank: 3, Secs: 290}},
		},
		{
			ID: 4, At: base.AddDate(0, 0, 3), Duel: true, Difficulty: "medium", Mode: "hardcore",
			Results: []TitleResult{{PlayerID: 1, Rank: 1, Secs: 170}, {PlayerID: 2, Rank: 2, Secs: 210}},
		},
		{
			ID: 5, At: base.AddDate(0, 0, 3), Duel: true, Difficulty: "medium", Mode: "hardcore",
			Results: []TitleResult{{PlayerID: 2, Rank: 1, Secs: 165}, {PlayerID: 1, Rank: 2, Secs: 215}},
		},
	}

	// Test across several weeks so every quest in all 3 pools is exercised.
	seen := map[string]bool{}
	for w := 1; w <= 9; w++ {
		res := EvaluateQuests(QuestInput{
			ChatID: -100, Year: 2026, Week: w, Loc: loc, ActivePlayers: 3, Games: games, PaceGames: 2,
		})
		if len(res) != 3 {
			t.Fatalf("week %d: got %d quests, want 3", w, len(res))
		}
		for _, q := range res {
			seen[q.Key] = true
			if !q.Done || q.Cur != q.Target {
				t.Errorf("week %d quest %s: got %d/%d done=%v, want done", w, q.Key, q.Cur, q.Target, q.Done)
			}
		}
	}
	if len(seen) != 9 {
		t.Errorf("expected all 9 quest keys to be exercised, got %d: %v", len(seen), seen)
	}
}
