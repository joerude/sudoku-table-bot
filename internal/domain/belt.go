package domain

// DuelBout is one decided duel in chronological order (oldest first).
type DuelBout struct {
	GameID   int64
	WinnerID int64
	LoserID  int64
}

// DuelBelt is the current Lineal Duel Championship state replayed from duel history.
// Like a boxing lineal belt, the first duel crowns the inaugural champion; after
// that the belt only changes hands when a challenger beats the reigning holder.
type DuelBelt struct {
	HolderID       int64 // current champion player ID (0 = vacant)
	Defenses       int   // successful consecutive title defenses by HolderID
	PrevHolderID   int64 // champion dethroned on LastGameID (when ChangedOnLast)
	LastGameID     int64 // game ID of the latest title bout
	ChangedOnLast  bool  // true when LastGameID crowned a new champion over PrevHolderID
	DefendedOnLast bool  // true when LastGameID was a title defense
	ClaimedOnLast  bool  // true when LastGameID claimed a vacant belt
}

// ComputeDuelBelt replays chronological duel bouts to compute the lineal duel
// belt. If active is non-nil and the current holder is no longer active, the
// belt becomes vacant so the next duel crowns a new champion.
func ComputeDuelBelt(bouts []DuelBout, active map[int64]bool) DuelBelt {
	var b DuelBelt
	for _, bout := range bouts {
		if bout.WinnerID == 0 || bout.LoserID == 0 || bout.WinnerID == bout.LoserID {
			continue
		}
		if b.HolderID != 0 && active != nil && !active[b.HolderID] {
			b = DuelBelt{} // vacated by removed player
		}
		switch {
		case b.HolderID == 0:
			b = DuelBelt{
				HolderID:      bout.WinnerID,
				LastGameID:    bout.GameID,
				ClaimedOnLast: true,
			}
		case bout.WinnerID == b.HolderID:
			b.Defenses++
			b.PrevHolderID = 0
			b.LastGameID = bout.GameID
			b.ChangedOnLast = false
			b.DefendedOnLast = true
			b.ClaimedOnLast = false
		case bout.LoserID == b.HolderID:
			b = DuelBelt{
				HolderID:      bout.WinnerID,
				PrevHolderID:  b.HolderID,
				LastGameID:    bout.GameID,
				ChangedOnLast: true,
			}
		}
	}
	if b.HolderID != 0 && active != nil && !active[b.HolderID] {
		return DuelBelt{}
	}
	return b
}
