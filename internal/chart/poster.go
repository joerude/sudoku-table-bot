package chart

import (
	"fmt"
	"image/color"
)

// Poster is a finished season's card: champion, final table, the race as an
// inset and the season's awards.
type Poster struct {
	Season    int
	Champion  string
	Points    int
	Standings []PosterRow // final order
	Awards    []Award
	Race      Race   // the inset; its Title is not drawn
	Footer    string // e.g. "42 игры · 21 сен → 14 ноя"
}

// PosterRow is one line of the final table.
type PosterRow struct {
	Name   string
	Points int
	Wins   int
}

// Award is one line of the awards block: what, and who with the value.
type Award struct {
	Title string // "Больше всех побед"
	Value string // "mister · 21"
}

const posterW = 1080

// Medal fills and numeral inks for places 1-3 (all pairs >= 4.5:1 WCAG AA).
var (
	medals   = []color.RGBA{rgb(0xf59e0b), rgb(0xcbd5e1), rgb(0xb45309)}
	medalInk = []color.RGBA{inkMain, inkMain, white}
)

// RenderPoster draws p as a PNG; its height follows the table and awards.
func RenderPoster(p Poster) ([]byte, error) {
	fs, err := newFaces()
	if err != nil {
		return nil, err
	}
	const rowH, awardH = 68.0, 54.0
	heroTop, heroBot := 36.0, 268.0
	tableCardTop := heroBot + 24
	tableTop := tableCardTop + 20
	tableCardBot := tableTop + rowH*float64(len(p.Standings)) + 16
	insetCardTop := tableCardBot + 24
	insetTop := insetCardTop + 44
	insetB := insetTop + 310
	insetCardBot := insetB + 64
	awardsCardTop := insetCardBot + 24
	awardsTop := awardsCardTop + 44
	h := int(insetCardBot + 80)
	if len(p.Awards) > 0 {
		h = int(awardsTop + 18 + awardH*float64(len(p.Awards)) + 84)
	}

	c := newCanvas(posterW, h)
	c.rect(0, 0, posterW, 8, medals[0])

	// Hero champion card with warm amber highlight tint.
	heroFill, heroBorder := rgb(0xfffbeb), rgb(0xfde68a)
	c.cardTinted(40, heroTop, posterW-40, heroBot, 20, heroFill, heroBorder)
	c.pill(fs.bold(20), 72, heroTop+52, 14, 5, pillAmberBg, medals[0], pillAmberInk, fmt.Sprintf("СЕЗОН %d", p.Season))
	c.text(fs.bold(72), 72, heroTop+150, inkMain, clip(p.Champion, 16))
	c.text(fs.bold(26), 72, heroTop+198, pillAmberInk, fmt.Sprintf("чемпион · %d %s", p.Points, pointsWord(p.Points)))
	trophyOn(c, posterW-156, heroTop+124, heroFill)

	// Final standings card.
	c.card(40, tableCardTop, posterW-40, tableCardBot, 18)
	for i, r := range p.Standings {
		y := tableTop + float64(i)*rowH
		if i%2 == 1 {
			c.rect(42, y-6, posterW-42, y+rowH-12, rowAltBg)
		}
		fill := gridColor
		numInk := inkMuted
		if i < len(medals) {
			fill = medals[i]
			numInk = medalInk[i]
		}
		c.disc(92, y+22, 22, fill)
		c.textCenter(fs.bold(22), 92, y+30, numInk, itoa(i+1))
		c.text(fs.bold(30), 134, y+32, inkMain, clip(r.Name, 18))
		c.textRight(fs.bold(24), posterW-72, y+31, inkMuted,
			fmt.Sprintf("%d %s · %d поб", r.Points, pointsWord(r.Points), r.Wins))
		if i < len(p.Standings)-1 {
			c.hline(72, posterW-72, y+rowH-12, 1.2, dividerColor)
		}
	}

	// Inset season race card.
	c.card(40, insetCardTop, posterW-40, insetCardBot, 18)
	c.text(fs.bold(22), 72, insetTop, inkHeading, "КАК ШЛА ГОНКА")
	drawLines(c, fs, box{l: 122, t: insetTop + 34, r: posterW - 224, b: insetB}, lineSpec{
		series:   p.Race.Series,
		xMax:     maxLen(p.Race.Series),
		goal:     p.Race.Target,
		goalLbl:  "цель " + itoa(p.Race.Target),
		fromZero: true,
		labels:   true,
		small:    true,
	})

	if len(p.Awards) > 0 {
		awardsCardBot := awardsTop + 14 + awardH*float64(len(p.Awards)) + 14
		c.card(40, awardsCardTop, posterW-40, awardsCardBot, 18)
		c.text(fs.bold(22), 72, awardsTop, inkHeading, "НАГРАДЫ СЕЗОНА")
		for i, a := range p.Awards {
			y := awardsTop + 52 + float64(i)*awardH
			c.text(fs.regular(24), 72, y, inkMuted, a.Title)
			c.textRight(fs.bold(24), posterW-72, y, inkMain, a.Value)
			if i < len(p.Awards)-1 {
				c.hline(72, posterW-72, y+18, 1.2, dividerColor)
			}
		}
	}

	if p.Footer != "" {
		c.textCenter(fs.regular(20), posterW/2, float64(h)-30, inkMuted, p.Footer)
	}
	return c.png()
}

// trophyOn draws a simple gold cup centred at (x, y) over bg (for handle cutouts).
func trophyOn(c *canvas, x, y float64, bg color.RGBA) {
	gold := medals[0]
	for _, hx := range []float64{x - 52, x + 52} { // handles
		c.disc(hx, y-34, 26, gold)
		c.disc(hx, y-34, 15, bg)
	}
	c.rect(x-52, y-74, x+52, y-20, gold) // bowl
	c.disc(x, y-20, 52, gold)
	c.rect(x-10, y+20, x+10, y+52, gold)         // stem
	c.roundRect(x-44, y+50, x+44, y+70, 6, gold) // base
}

// pointsWord is the Russian plural of "очко" for n.
func pointsWord(n int) string {
	n %= 100
	switch {
	case n >= 11 && n <= 14:
		return "очков"
	case n%10 == 1:
		return "очко"
	case n%10 >= 2 && n%10 <= 4:
		return "очка"
	}
	return "очков"
}
