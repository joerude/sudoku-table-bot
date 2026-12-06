package bot

import (
	"fmt"
	"log"
	"strings"

	"github.com/joerude/sudoku-bot-telegram/internal/domain"
	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

// featStakes adds a one-line pre-game intrigue preview to new game cards and
// /invite calls: what is actually on the line in the upcoming game (closing
// the season, taking the Elo crown, snapping a win streak, overtaking in the
// season table, or reaching the next co-op star).
const featStakes = "stakes"

// evStakesShown logs a shown pre-game stakes line; detail is the kind
// ("close", "crown", "streak", "overtake", "coop").
const evStakesShown = "stakes_shown"

// preGameStakes builds a single crisp line about what the upcoming seasonal
// game can decide, plus its kind for logging. Empty when nothing notable is at
// stake or the mechanic is switched off.
func (b *Bot) preGameStakes(chatID int64, logIt bool) string {
	return b.preGameStakesFor(chatID, "", logIt)
}

// preGameStakesFor is preGameStakes with an optional board difficulty so the
// historical commentator can surface difficulty dominance when no hot seasonal
// stake applies.
func (b *Bot) preGameStakesFor(chatID int64, difficulty string, logIt bool) string {
	if !b.featureOn(chatID, featStakes) {
		return ""
	}
	line, kind := b.computePreGameStakes(chatID)
	if line == "" {
		line, kind = b.stakesHistoryFallback(chatID, difficulty)
	}
	if line == "" {
		return ""
	}
	if logIt {
		b.logEvent(storage.Event{ChatID: chatID, Kind: evStakesShown, Detail: kind})
	}
	return line
}

func (b *Bot) computePreGameStakes(chatID int64) (line, kind string) {
	season, err := b.st.ActiveSeason(chatID)
	if err != nil || season == nil {
		return "", ""
	}
	standings, err := b.st.Standings(chatID, season.ID)
	if err != nil {
		log.Printf("preGameStakes.standings: %v", err)
		return "", ""
	}

	// 1. Season close within 1–2 wins.
	if len(standings) >= 2 && len(season.PointsTable) > 0 && season.Target > 0 {
		win := season.PointsTable[0]
		lead := standings[0]
		if win > 0 && lead.Points < season.Target {
			if lead.Points+win >= season.Target {
				return fmt.Sprintf("🎯 На кону финал сезона: победа <b>%s</b> закрывает сезон (%d/%d)",
					esc(lead.Name), lead.Points, season.Target), "close"
			}
			if lead.Points+2*win >= season.Target {
				return fmt.Sprintf("🎯 До финала сезона 2 победы у <b>%s</b> (%d/%d)",
					esc(lead.Name), lead.Points, season.Target), "close"
			}
		}
	}

	// 2. Eternal Elo crown within one game's reach.
	if games, err := b.st.GamesForRating(chatID); err == nil && len(games) > 0 {
		active := b.activePlayerSet(chatID)
		r := domain.ComputeRatingsActive(games, active)
		if len(r.Ladder) >= 2 && r.Crown != 0 {
			top, second := r.Ladder[0], r.Ladder[1]
			if top.PlayerID == r.Crown {
				_, _, gainSecond, _ := domain.DuelStakes(games, second.PlayerID, top.PlayerID)
				if gainSecond > 0 && top.Rating-second.Rating <= 2*gainSecond {
					names, nerr := b.st.PlayerNames(chatID)
					if nerr == nil && names[top.PlayerID] != "" && names[second.PlayerID] != "" {
						return fmt.Sprintf("👑 На кону корона: победа <b>%s</b> может сместить <b>%s</b> (%d vs %d)",
							esc(names[second.PlayerID]), esc(names[top.PlayerID]), second.Rating, top.Rating), "crown"
					}
				}
			}
		}
	}

	// 3. Active win-streak bounty (>= 3 wins in a row).
	if name, n := b.longestWinStreak(chatID); n >= 3 && name != "" {
		return fmt.Sprintf("🔥 Серия <b>%s</b>: %d %s подряд · кто собьёт?",
			esc(name), n, plural(n, "победа", "победы", "побед")), "streak"
	}

	// 4. Single-win overtake in the season table (only once somebody has scored).
	if len(standings) >= 2 && standings[0].Points > 0 {
		if ov := stakeLine(standings, season.PointsTable, 0); ov != "" {
			return "🎯 На кону: " + strings.TrimPrefix(ov, "⏭ "), "overtake"
		}
	}

	// 5. Shared co-op goal is 1 clean board away from the next star.
	if tiers := b.coopTiers(season); len(tiers) > 0 {
		if clean, ok := b.coopClean(season, ""); ok {
			stars := domain.CoopStars(clean, tiers)
			if stars < len(tiers) && tiers[stars]-clean == 1 {
				return fmt.Sprintf("🌟 На кону: 1 чистая доска до %s звезды %s",
					coopOrdinal(coopOrdinalsGen, stars), coopStarsText(stars+1)), "coop"
			}
		}
	}

	return "", ""
}
