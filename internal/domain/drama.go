package domain

// Race drama kinds extracted from live progress samples.
const (
	DramaComeback = "comeback"
	DramaSwings   = "swings"
	DramaSprint   = "sprint"
	DramaClean    = "clean"
)

// RaceSample is one progress snapshot during a round (seconds since round start).
type RaceSample struct {
	AtSecs int
	Open   int
	Solved map[int64]int
	Wrong  map[int64]int
}

// RacePlayer is one recorded participant of the race.
type RacePlayer struct {
	ID         int64
	Rank       int // 1-based place; 0 = DNF
	FinishSecs int // solve time in seconds; 0 = unknown or DNF
}

// RaceDrama is the single most notable narrative moment of a race, or empty
// (Kind == "") when the race was straightforward.
type RaceDrama struct {
	Kind     string
	PlayerID int64 // hero of the highlight (0 for swings)
	Value    int   // deficit cells (comeback), lead changes (swings), cells/min (sprint), open cells (clean)
}

const (
	dramaMinSamples    = 4
	dramaComebackMin   = 8  // minimum cells behind to count as a comeback
	dramaComebackPct   = 15 // or 15% of open cells, whichever is larger
	dramaLeadMargin    = 2  // cells ahead of #2 to count as sole leader
	dramaMinSwings     = 2  // lead changes needed for "swings"
	dramaSprintMin     = 14 // minimum cells solved in ~1 min
	dramaSprintPct     = 28 // or 28% of open cells, whichever is larger
	dramaSprintMinSpan = 40 // lower bound of the 1-minute burst window (secs)
	dramaSprintMaxSpan = 80 // upper bound of the 1-minute burst window (secs)
)

// AnalyzeRace inspects live progress samples and picks the single strongest
// narrative moment of the round (comeback > lead swings > sprint > clean hard).
func AnalyzeRace(samples []RaceSample, players []RacePlayer, difficulty, mode string) RaceDrama {
	if len(samples) < dramaMinSamples || len(players) < 2 {
		return RaceDrama{}
	}
	open := 0
	for _, s := range samples {
		if s.Open > open {
			open = s.Open
		}
	}
	if open <= 0 {
		return RaceDrama{}
	}

	var winner *RacePlayer
	byID := make(map[int64]RacePlayer, len(players))
	for i := range players {
		byID[players[i].ID] = players[i]
		if players[i].Rank == 1 && winner == nil {
			winner = &players[i]
		}
	}
	if winner == nil {
		return RaceDrama{}
	}

	// 1. Comeback: winner trailed by at least max(8, 15% of open) before finishing.
	comebackMin := max(dramaComebackMin, open*dramaComebackPct/100)
	maxDeficit := 0
	for _, s := range samples {
		if winner.FinishSecs > 0 && s.AtSecs >= winner.FinishSecs {
			continue
		}
		wSolved := min(s.Solved[winner.ID], open)
		otherMax := 0
		for _, p := range players {
			if p.ID == winner.ID {
				continue
			}
			v := min(s.Solved[p.ID], open)
			if p.FinishSecs > 0 && s.AtSecs >= p.FinishSecs {
				v = open
			}
			if v > otherMax {
				otherMax = v
			}
		}
		if d := otherMax - wSolved; d > maxDeficit {
			maxDeficit = d
		}
	}
	if maxDeficit >= comebackMin {
		return RaceDrama{Kind: DramaComeback, PlayerID: winner.ID, Value: maxDeficit}
	}

	// 2. Lead swings: sole leader (by >= 2 cells) changed hands at least twice.
	swings := countLeadSwings(samples, players, open, winner.ID)
	if swings >= dramaMinSwings {
		return RaceDrama{Kind: DramaSwings, Value: swings}
	}

	// 3. Closing/mid-race sprint: blazing ~1-minute burst by any participant.
	sprintMin := max(dramaSprintMin, open*dramaSprintPct/100)
	bestSprint, sprintHero := 0, int64(0)
	for _, p := range players {
		gain := maxBurst(samples, p, open)
		if gain > bestSprint {
			bestSprint, sprintHero = gain, p.ID
		}
	}
	if bestSprint >= sprintMin {
		return RaceDrama{Kind: DramaSprint, PlayerID: sprintHero, Value: bestSprint}
	}

	// 4. Clean hardcore solve on Hard or Extreme: zero mistakes seen in any sample.
	if mode == "hardcore" && (difficulty == "hard" || difficulty == "extreme") {
		if cleanWinner(samples, *winner) {
			return RaceDrama{Kind: DramaClean, PlayerID: winner.ID, Value: open}
		}
	}
	return RaceDrama{}
}

// countLeadSwings counts transitions between distinct sole leaders (ahead by
// dramaLeadMargin cells), including the winner overtaking at the finish.
func countLeadSwings(samples []RaceSample, players []RacePlayer, open int, winnerID int64) int {
	var leader int64
	swings := 0
	for _, s := range samples {
		top1, top2 := -1, -1
		var topID int64
		for _, p := range players {
			v := min(s.Solved[p.ID], open)
			if p.FinishSecs > 0 && s.AtSecs >= p.FinishSecs {
				v = open
			}
			if v > top1 {
				top2 = top1
				top1, topID = v, p.ID
			} else if v > top2 {
				top2 = v
			}
		}
		if top1 <= 0 || top1-top2 < dramaLeadMargin {
			continue
		}
		if leader != 0 && leader != topID {
			swings++
		}
		leader = topID
	}
	if leader != 0 && leader != winnerID {
		swings++
	}
	return swings
}

// maxBurst finds a player's biggest cell gain over a ~1-minute window.
func maxBurst(samples []RaceSample, p RacePlayer, open int) int {
	best := 0
	valAt := func(s RaceSample) int {
		if p.FinishSecs > 0 && s.AtSecs >= p.FinishSecs {
			return open
		}
		return min(s.Solved[p.ID], open)
	}
	for i := 0; i < len(samples); i++ {
		if p.FinishSecs > 0 && samples[i].AtSecs >= p.FinishSecs {
			break
		}
		vi := valAt(samples[i])
		for j := i + 1; j < len(samples); j++ {
			dt := samples[j].AtSecs - samples[i].AtSecs
			if dt < dramaSprintMinSpan {
				continue
			}
			if dt > dramaSprintMaxSpan {
				break
			}
			if g := valAt(samples[j]) - vi; g > best {
				best = g
			}
		}
	}
	return best
}

// cleanWinner reports whether the winner had zero wrong cells in every sample
// up to their finish (with at least dramaMinSamples samples observed).
func cleanWinner(samples []RaceSample, winner RacePlayer) bool {
	seen := 0
	for _, s := range samples {
		if winner.FinishSecs > 0 && s.AtSecs > winner.FinishSecs {
			continue
		}
		seen++
		if s.Wrong[winner.ID] > 0 {
			return false
		}
	}
	return seen >= dramaMinSamples
}
