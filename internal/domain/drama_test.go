package domain

import "testing"

func TestAnalyzeRaceComeback(t *testing.T) {
	players := []RacePlayer{
		{ID: 1, Rank: 1, FinishSecs: 200},
		{ID: 2, Rank: 2, FinishSecs: 220},
	}
	samples := []RaceSample{
		{AtSecs: 30, Open: 50, Solved: map[int64]int{1: 5, 2: 18}},
		{AtSecs: 60, Open: 50, Solved: map[int64]int{1: 12, 2: 26}}, // -14 cells behind
		{AtSecs: 120, Open: 50, Solved: map[int64]int{1: 30, 2: 34}},
		{AtSecs: 180, Open: 50, Solved: map[int64]int{1: 45, 2: 40}},
	}
	got := AnalyzeRace(samples, players, "medium", "hardcore")
	if got.Kind != DramaComeback || got.PlayerID != 1 || got.Value != 14 {
		t.Errorf("got %+v, want comeback by 1 of 14 cells", got)
	}
}

func TestAnalyzeRaceSwings(t *testing.T) {
	players := []RacePlayer{
		{ID: 1, Rank: 1, FinishSecs: 240},
		{ID: 2, Rank: 2, FinishSecs: 250},
	}
	samples := []RaceSample{
		{AtSecs: 40, Open: 50, Solved: map[int64]int{1: 10, 2: 5}},   // 1 leads
		{AtSecs: 80, Open: 50, Solved: map[int64]int{1: 16, 2: 21}},  // 2 leads (swing 1, deficit 5 < 8)
		{AtSecs: 140, Open: 50, Solved: map[int64]int{1: 31, 2: 27}}, // 1 leads (swing 2)
		{AtSecs: 200, Open: 50, Solved: map[int64]int{1: 40, 2: 44}}, // 2 leads (swing 3) -> 1 wins (swing 4)
	}
	got := AnalyzeRace(samples, players, "medium", "hardcore")
	if got.Kind != DramaSwings || got.Value != 4 {
		t.Errorf("got %+v, want swings = 4", got)
	}
}

func TestAnalyzeRaceSprint(t *testing.T) {
	players := []RacePlayer{
		{ID: 1, Rank: 1, FinishSecs: 180},
		{ID: 2, Rank: 2, FinishSecs: 240},
	}
	samples := []RaceSample{
		{AtSecs: 20, Open: 50, Solved: map[int64]int{1: 6, 2: 4}},
		{AtSecs: 60, Open: 50, Solved: map[int64]int{1: 14, 2: 10}},
		{AtSecs: 120, Open: 50, Solved: map[int64]int{1: 32, 2: 18}}, // +18 cells in 60s
		{AtSecs: 160, Open: 50, Solved: map[int64]int{1: 44, 2: 25}},
	}
	got := AnalyzeRace(samples, players, "medium", "hardcore")
	if got.Kind != DramaSprint || got.PlayerID != 1 || got.Value != 18 {
		t.Errorf("got %+v, want sprint by 1 of 18 cells", got)
	}
}

func TestAnalyzeRaceCleanHardcoreOnlyHardAndExtreme(t *testing.T) {
	players := []RacePlayer{
		{ID: 1, Rank: 1, FinishSecs: 400},
		{ID: 2, Rank: 2, FinishSecs: 450},
	}
	samples := []RaceSample{
		{AtSecs: 60, Open: 54, Solved: map[int64]int{1: 10, 2: 8}},
		{AtSecs: 150, Open: 54, Solved: map[int64]int{1: 20, 2: 16}},
		{AtSecs: 240, Open: 54, Solved: map[int64]int{1: 32, 2: 26}},
		{AtSecs: 330, Open: 54, Solved: map[int64]int{1: 44, 2: 36}},
	}
	// Medium does not fire clean (would be wallpaper).
	if got := AnalyzeRace(samples, players, "medium", "hardcore"); got.Kind != "" {
		t.Errorf("medium must not fire clean: %+v", got)
	}
	// Hard hardcore fires clean.
	if got := AnalyzeRace(samples, players, "hard", "hardcore"); got.Kind != DramaClean || got.PlayerID != 1 {
		t.Errorf("hard hardcore must fire clean: %+v", got)
	}
	// One wrong cell cancels clean.
	samples[2].Wrong = map[int64]int{1: 1}
	if got := AnalyzeRace(samples, players, "hard", "hardcore"); got.Kind != "" {
		t.Errorf("wrong cell must cancel clean: %+v", got)
	}
}

func TestAnalyzeRaceTooFewSamples(t *testing.T) {
	players := []RacePlayer{{ID: 1, Rank: 1, FinishSecs: 90}, {ID: 2, Rank: 2, FinishSecs: 100}}
	samples := []RaceSample{
		{AtSecs: 20, Open: 50, Solved: map[int64]int{1: 5, 2: 20}},
		{AtSecs: 40, Open: 50, Solved: map[int64]int{1: 25, 2: 25}},
	}
	if got := AnalyzeRace(samples, players, "hard", "hardcore"); got.Kind != "" {
		t.Errorf("too few samples must return empty: %+v", got)
	}
}
