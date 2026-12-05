package chart

// Replay is one game as it went: cells solved per player over time. Series
// points sit Step seconds apart from each player's start; a finisher's line
// ends at Open, the others stop where the bot last saw them.
type Replay struct {
	Title     string // "Ход игры · QWER"
	Tag       string // e.g. "Medium · Hardcore"
	Meta      string // when and how long, e.g. "Пн, 23 ноября · 09:13 · 5 мин 12 с"
	Open      int    // cells to solve: the finish line
	Step      int    // seconds per x unit, a divisor of 60
	Series    []Series
	Rows      []ReplayRow // the standing right of the plot, in place order
	Quote     string      // the winner's /phrase, drawn under the plot ("" = none)
	By        string      // the winner's name, after the quote
	Highlight string      // race drama highlight drawn right-aligned on the meta line ("" = none)
}

// ReplayRow is one line of the standing next to the replay.
type ReplayRow struct {
	Slot  int    // index of the player's series: the colour
	Place int    // 1-based finish place; 0 = did not finish
	Name  string // player name
	Value string // "2:59" or "18/51"
}

const (
	replayW, replayH = 1200, 720
	replayTableW     = 330 // the standing column right of the plot
	quoteRunes       = 80  // the /phrase limit plus room for the name
)

// RenderReplay draws r as a PNG.
func RenderReplay(r Replay) ([]byte, error) {
	fs, err := newFaces()
	if err != nil {
		return nil, err
	}
	step := r.Step
	if step <= 0 || 60%step != 0 {
		step = 10
	}
	perMin := 60 / step
	xMax := maxLen(r.Series)

	c := newCanvas(replayW, replayH)
	c.rect(0, 0, replayW, 6, accentPrimary)
	c.text(fs.bold(34), 32, 56, inkHeading, r.Title)
	if r.Tag != "" {
		c.pillRight(fs.bold(20), replayW-32, 52, 14, 6, pillBg, pillBorder, inkHeading, r.Tag)
	}
	if r.Meta != "" {
		c.text(fs.regular(22), 32, 94, inkMuted, r.Meta)
	}
	if h := drawable(fontBd, r.Highlight); h != "" {
		c.pillRight(fs.bold(20), replayW-32, 94, 14, 5, pillAmberBg, accentAmber, pillAmberInk, clip(h, 44))
	}

	cardBottom := float64(replayH - 22)
	if q := drawable(fontRegular, r.Quote); q != "" {
		q = "«" + q + "»"
		if by := drawable(fontRegular, r.By); by != "" {
			q += " · " + by
		}
		cardBottom = float64(replayH - 74)
		c.cardTinted(24, cardBottom+12, replayW-24, replayH-18, 12, pillBg, pillBorder)
		c.text(fs.regular(22), 44, replayH-32, inkHeading, clip(q, quoteRunes))
	}

	standL := float64(replayW - replayTableW - 16)
	plotCardR := standL - 16
	c.card(24, 124, plotCardR, cardBottom, 16)
	c.card(standL, 124, replayW-24, cardBottom, 16)

	plot := box{l: 92, t: 176, r: plotCardR - 28, b: cardBottom - 62}
	c.text(fs.bold(18), 44, plot.t-22, inkMuted, "КЛЕТКИ")
	drawLines(c, fs, plot, lineSpec{
		series:   r.Series,
		xMax:     xMax,
		goal:     r.Open,
		fromZero: true,
		capGoal:  true,
		large:    true,
		xTitle:   "минуты",
		xStep:    niceStep(xMax/perMin, 8) * perMin,
		xFmt:     func(x int) string { return itoa(x / perMin) },
	})
	drawStanding(c, fs, standL+20, 164, replayW-44, r.Rows)
	return c.png()
}

// drawStanding lists the rows inside the right standing card: header, medal
// rank badge, colour dot, name and value.
func drawStanding(c *canvas, fs *faces, x, y, right float64, rows []ReplayRow) {
	c.text(fs.bold(18), x, y, inkMuted, "ИТОГ")
	c.hline(x, right, y+14, 1.5, dividerColor)
	y += 52
	place, name, value := fs.bold(20), fs.bold(24), fs.bold(24)
	for i, row := range rows {
		if row.Place > 0 {
			badgeFill := dividerColor
			badgeInk := inkMuted
			if row.Place <= len(medals) {
				badgeFill = medals[row.Place-1]
				badgeInk = medalInk[row.Place-1]
			}
			c.disc(x+14, y-8, 14, badgeFill)
			c.textCenter(place, x+14, y-1, badgeInk, itoa(row.Place))
		}
		c.disc(x+44, y-8, 7, slot(row.Slot))
		c.textRight(value, right, y, inkMain, row.Value)
		room := right - measure(value, row.Value) - 14 - (x + 60)
		n := drawable(fontBd, row.Name)
		for k := 12; k > 1 && measure(name, n) > room; k-- {
			n = clip(n, k)
		}
		c.text(name, x+60, y, inkMain, n)
		if i < len(rows)-1 {
			c.hline(x, right, y+18, 1, dividerColor)
		}
		y += 54
	}
}
