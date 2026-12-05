package bot

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/joerude/sudoku-bot-telegram/internal/domain"
	"github.com/joerude/sudoku-bot-telegram/internal/storage"
	"github.com/joerude/sudoku-bot-telegram/internal/usdoku"
)

// featDrama adds a one-line race highlight (comeback, lead swings, burst sprint,
// or zero-error hard solve) to the result post and the «Ход игры» picture.
const featDrama = "drama"

// evDramaShown logs the race's narrative highlight; player_id = hero (0 for
// swings), detail = "<kind>:<value>". Logged even when the mechanic is off so
// edits/restarts keep it and /metrics can count how often drama occurs.
const evDramaShown = "drama_shown"

func cellsWord(n int) string {
	return plural(n, "клетка", "клетки", "клеток")
}

func cellsAccWord(n int) string {
	return plural(n, "клетку", "клетки", "клеток")
}

// dramaDetail encodes a RaceDrama into bot_events.detail.
func dramaDetail(d domain.RaceDrama) string {
	return fmt.Sprintf("%s:%d", d.Kind, d.Value)
}

// parseDramaDetail reads "<kind>:<value>" back.
func parseDramaDetail(s string) (kind string, value int, ok bool) {
	k, v, found := strings.Cut(s, ":")
	if !found || k == "" {
		return "", 0, false
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return "", 0, false
	}
	return k, n, true
}

// dramaLine renders the result post's HTML highlight line.
func dramaLine(kind, name string, value int) string {
	switch kind {
	case domain.DramaComeback:
		if name == "" {
			return ""
		}
		return fmt.Sprintf("🔄 Камбэк: <b>%s</b> · -%d %s по ходу, и победа",
			esc(name), value, cellsWord(value))
	case domain.DramaSwings:
		return fmt.Sprintf("🎢 Качели: лидер менялся %d %s",
			value, plural(value, "раз", "раза", "раз"))
	case domain.DramaSprint:
		if name == "" {
			return ""
		}
		return fmt.Sprintf("💨 Рывок: <b>%s</b> · +%d %s за минуту",
			esc(name), value, cellsAccWord(value))
	case domain.DramaClean:
		if name == "" {
			return ""
		}
		return fmt.Sprintf("✨ Чистое решение без ошибок: <b>%s</b>", esc(name))
	}
	return ""
}

// dramaPlain renders the highlight without HTML or emoji, for the replay PNG.
func dramaPlain(kind, name string, value int) string {
	switch kind {
	case domain.DramaComeback:
		if name == "" {
			return ""
		}
		return fmt.Sprintf("Камбэк: %s (-%d %s)", name, value, cellsWord(value))
	case domain.DramaSwings:
		return fmt.Sprintf("Качели: %d %s лидера", value, plural(value, "смена", "смены", "смен"))
	case domain.DramaSprint:
		if name == "" {
			return ""
		}
		return fmt.Sprintf("Рывок: %s (+%d %s/мин)", name, value, cellsWord(value))
	case domain.DramaClean:
		if name == "" {
			return ""
		}
		return fmt.Sprintf("Без ошибок: %s", name)
	}
	return ""
}

// logRaceDrama analyzes the live progress samples at auto-record time and
// stores the race's highlight in bot_events.
func (b *Bot) logRaceDrama(game *storage.Game, info *usdoku.GameInfo) {
	samples := peekReplay(game.ID)
	if len(samples) < replayMinSamples || info == nil {
		return
	}
	rows, err := b.st.GameResults(game.ID)
	if err != nil {
		log.Printf("logRaceDrama.results %d: %v", game.ID, err)
		return
	}
	recorded := make(map[int64]storage.ResultRow, len(rows))
	for _, r := range rows {
		recorded[r.PlayerID] = r
	}
	nickToID := map[string]int64{}
	var players []domain.RacePlayer
	for _, p := range info.Players {
		pl, err := b.st.PlayerByNick(game.ChatID, p.Name)
		if err != nil || pl == nil {
			continue
		}
		row, ok := recorded[pl.ID]
		if !ok {
			continue
		}
		nickToID[p.Name] = pl.ID
		players = append(players, domain.RacePlayer{
			ID:         pl.ID,
			Rank:       row.Rank,
			FinishSecs: row.Duration,
		})
	}
	if len(players) < 2 {
		return
	}
	start, samples := roundWindow(info.Info.StartedAt, samples)
	if len(samples) < replayMinSamples {
		return
	}
	if lead := idleLead(start, samples); lead > 0 {
		start = start.Add(time.Duration(lead) * time.Second)
	}
	rs := make([]domain.RaceSample, 0, len(samples))
	for _, s := range samples {
		t := int(s.at.Sub(start).Seconds())
		if t <= 0 {
			continue
		}
		solved := make(map[int64]int, len(nickToID))
		wrong := make(map[int64]int, len(nickToID))
		for nick, id := range nickToID {
			if v := s.solved[nick]; v > 0 {
				solved[id] = v
			}
			if v := s.wrong[nick]; v > 0 {
				wrong[id] = v
			}
		}
		rs = append(rs, domain.RaceSample{AtSecs: t, Open: s.open, Solved: solved, Wrong: wrong})
	}
	d := domain.AnalyzeRace(rs, players, game.Difficulty.String, game.Mode.String)
	if d.Kind == "" {
		return
	}
	b.logEvent(storage.Event{
		ChatID:   game.ChatID,
		GameID:   game.ID,
		PlayerID: d.PlayerID,
		Kind:     evDramaShown,
		Detail:   dramaDetail(d),
	})
}

// loadDrama reads the game's newest logged drama highlight, if featDrama is on.
func (b *Bot) loadDrama(game *storage.Game) (kind, name string, value int, ok bool) {
	if !b.featureOn(game.ChatID, featDrama) {
		return "", "", 0, false
	}
	events, err := b.st.GameEvents(game.ChatID, game.ID, evDramaShown)
	if err != nil || len(events) == 0 {
		return "", "", 0, false
	}
	last := events[len(events)-1]
	k, val, parsed := parseDramaDetail(last.Detail)
	if !parsed {
		return "", "", 0, false
	}
	if last.PlayerID > 0 {
		if p, err := b.st.PlayerByID(last.PlayerID); err == nil && p != nil {
			name = p.Name
		}
	}
	return k, name, val, true
}

// dramaFooter is the result post's race-drama line, "" when off or none.
func (b *Bot) dramaFooter(game *storage.Game) string {
	k, name, val, ok := b.loadDrama(game)
	if !ok {
		return ""
	}
	line := dramaLine(k, name, val)
	if line == "" {
		return ""
	}
	return "\n\n" + line
}

// dramaHighlight returns the plain-text highlight for the «Ход игры» PNG.
func (b *Bot) dramaHighlight(game *storage.Game) string {
	k, name, val, ok := b.loadDrama(game)
	if !ok {
		return ""
	}
	return dramaPlain(k, name, val)
}
