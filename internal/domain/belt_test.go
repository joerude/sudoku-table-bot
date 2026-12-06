package domain

import "testing"

func TestComputeDuelBelt(t *testing.T) {
	if b := ComputeDuelBelt(nil, nil); b.HolderID != 0 {
		t.Fatalf("empty bouts belt = %+v, want vacant", b)
	}

	bouts := []DuelBout{
		{GameID: 1, WinnerID: 10, LoserID: 20}, // 10 claims vacant belt
		{GameID: 2, WinnerID: 20, LoserID: 30}, // non-title bout (10 not involved)
		{GameID: 3, WinnerID: 10, LoserID: 30}, // 10 defends (#1)
		{GameID: 4, WinnerID: 10, LoserID: 20}, // 10 defends (#2)
	}
	b := ComputeDuelBelt(bouts, nil)
	if b.HolderID != 10 || b.Defenses != 2 || !b.DefendedOnLast || b.LastGameID != 4 {
		t.Fatalf("after 2 defenses = %+v", b)
	}

	// 20 beats 10 -> belt changes hands!
	bouts = append(bouts, DuelBout{GameID: 5, WinnerID: 20, LoserID: 10})
	b = ComputeDuelBelt(bouts, nil)
	if b.HolderID != 20 || b.PrevHolderID != 10 || b.Defenses != 0 || !b.ChangedOnLast || b.LastGameID != 5 {
		t.Fatalf("after belt change = %+v", b)
	}

	// Inactive holder vacates the belt.
	vacated := ComputeDuelBelt(bouts, map[int64]bool{10: true, 30: true})
	if vacated.HolderID != 0 {
		t.Fatalf("inactive holder must vacate belt, got %+v", vacated)
	}
}
