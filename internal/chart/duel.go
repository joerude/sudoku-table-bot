package chart

import (
	"fmt"
	"image/color"
	"strings"
)

// DuelFighter is one side of a DuelCard fight-night poster.
type DuelFighter struct {
	Name    string
	Rating  int  // Elo rating (0 = hidden)
	Gain    int  // +Elo on win (0 = hidden)
	Loss    int  // -Elo on loss (positive number, 0 = hidden)
	HasBelt bool // reigning holder of the Lineal Duel Belt
}

// DuelCard is the input for RenderDuelCard: an upcoming 1v1 fight poster.
type DuelCard struct {
	Title      string // e.g. "ДУЭЛЬ · MEDIUM" or "СЕРИЯ BO3 · HARD"
	TitleFight bool   // belt is on the line
	BeltNote   string // e.g. "БОЙ ЗА ПОЯС · 2 ЗАЩИТЫ"
	A, B       DuelFighter
	WinsA      int    // all-time H2H wins for A
	WinsB      int    // all-time H2H wins for B
	Streak     string // e.g. "последние 3 за Дима"
	Code       string // optional usdoku room code
}

const (
	duelW = 1080
	duelH = 560
)

// RenderDuelCard draws a fight-night versus card PNG matching the Sudoku League
// design system (light card surface, cobalt vs orange corners, amber title-fight
// accents, WCAG AA contrast).
func RenderDuelCard(d DuelCard) ([]byte, error) {
	fs, err := newFaces()
	if err != nil {
		return nil, err
	}
	c := newCanvas(duelW, duelH)

	barCol := accentPrimary
	if d.TitleFight {
		barCol = medals[0]
	}
	c.rect(0, 0, duelW, 8, barCol)

	// Header pills.
	title := strings.ToUpper(d.Title)
	if title == "" {
		title = "ДУЭЛЬ"
	}
	c.pill(fs.bold(20), 40, 62, 16, 6, pillBg, pillBorder, inkHeading, title)
	if d.TitleFight {
		badge := d.BeltNote
		if badge == "" {
			badge = "БОЙ ЗА ПОЯС"
		}
		c.pillRight(fs.bold(20), duelW-40, 62, 16, 6, pillAmberBg, medals[0], pillAmberInk, strings.ToUpper(badge))
	} else if d.Code != "" {
		c.textRight(fs.regular(20), duelW-40, 64, inkMuted, "usdoku.com/"+d.Code)
	}

	// Fighter A (left corner, cobalt blue) and Fighter B (right corner, orange).
	const cardTop, cardBot = 100.0, 366.0
	drawFighterCard(c, fs, 40, cardTop, 502, cardBot, slots[0], d.A)
	drawFighterCard(c, fs, 578, cardTop, duelW-40, cardBot, slots[1], d.B)

	// Center VS medallion overlapping the gutter.
	cx, cy := float64(duelW)/2, (cardTop+cardBot)/2
	c.disc(cx, cy, 46, surface)
	c.disc(cx, cy, 38, barCol)
	vsInk := white
	if d.TitleFight {
		vsInk = inkMain
	}
	c.textCenter(fs.bold(28), cx, cy+10, vsInk, "VS")

	// Bottom H2H card.
	const hTop, hBot = 390.0, 524.0
	c.card(40, hTop, duelW-40, hBot, 16)
	c.text(fs.bold(18), 68, hTop+38, inkHeading, "ЛИЧНЫЕ ВСТРЕЧИ")
	if d.Streak != "" {
		c.textCenter(fs.regular(18), cx, hTop+38, inkMuted, clip(d.Streak, 34))
	}
	total := d.WinsA + d.WinsB
	scoreStr := fmt.Sprintf("%d : %d", d.WinsA, d.WinsB)
	if total == 0 {
		scoreStr = "ПЕРВАЯ ВСТРЕЧА"
	}
	c.textRight(fs.bold(22), duelW-68, hTop+39, inkMain, scoreStr)

	// Proportional H2H split bar.
	const barX0, barX1, barY0, barY1 = 68.0, duelW - 68.0, hTop + 62, hTop + 88
	barW := barX1 - barX0
	c.roundRect(barX0, barY0, barX1, barY1, 13, dividerColor)
	if total > 0 {
		fracA := float64(d.WinsA) / float64(total)
		splitX := barX0 + barW*fracA
		if d.WinsA > 0 {
			right := splitX - 2
			if d.WinsB == 0 {
				right = barX1
			}
			if right > barX0+12 {
				c.roundRect(barX0, barY0, right, barY1, 13, slots[0])
			}
		}
		if d.WinsB > 0 {
			left := splitX + 2
			if d.WinsA == 0 {
				left = barX0
			}
			if barX1 > left+12 {
				c.roundRect(left, barY0, barX1, barY1, 13, slots[1])
			}
		}
	}

	// Footer under the bar.
	c.text(fs.regular(16), 68, hBot-14, inkMuted, clip(d.A.Name, 16))
	if d.Code != "" {
		c.textCenter(fs.regular(16), cx, hBot-14, inkMuted, "usdoku.com/"+d.Code)
	}
	c.textRight(fs.regular(16), duelW-68, hBot-14, inkMuted, clip(d.B.Name, 16))

	return c.png()
}

func drawFighterCard(c *canvas, fs *faces, x0, y0, x1, y1 float64, accent color.RGBA, f DuelFighter) {
	if f.HasBelt {
		c.cardTinted(x0, y0, x1, y1, 18, rgb(0xfffbeb), medals[0])
	} else {
		c.card(x0, y0, x1, y1, 18)
	}
	// Corner color stripe across the top edge.
	c.roundRect(x0+18, y0+14, x1-18, y0+22, 4, accent)

	cx := (x0 + x1) / 2
	if f.HasBelt {
		c.pill(fs.bold(16), x0+24, y0+60, 12, 4, pillAmberBg, medals[0], pillAmberInk, "ЧЕМПИОН ПОЯСА")
	}

	nameY := y0 + 132
	if !f.HasBelt {
		nameY = y0 + 118
	}
	c.textCenter(fs.bold(42), cx, nameY, inkMain, clip(f.Name, 13))

	if f.Rating > 0 {
		c.textCenter(fs.bold(24), cx, nameY+48, inkHeading, fmt.Sprintf("Elo %d", f.Rating))
	}
	if f.Gain > 0 || f.Loss > 0 {
		stakes := fmt.Sprintf("победа +%d · поражение -%d", f.Gain, f.Loss)
		c.textCenter(fs.regular(18), cx, y1-30, inkMuted, stakes)
	}
}
