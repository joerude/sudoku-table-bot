package chart

import "strconv"

// Rating is the eternal Elo history: one line per player from their first
// rated game (at the start rating) to now, x = rated games of the chat.
type Rating struct {
	Title    string
	Subtitle string
	Games    int // x runs 0..Games
	Series   []Series
}

// RenderRating draws r as a PNG.
func RenderRating(r Rating) ([]byte, error) {
	fs, err := newFaces()
	if err != nil {
		return nil, err
	}
	c := newCanvas(raceW, raceH)
	c.rect(0, 0, raceW, 6, accentPrimary)
	c.text(fs.bold(32), 40, 54, inkHeading, r.Title)
	if r.Subtitle != "" {
		c.text(fs.regular(20), 40, 86, inkMuted, r.Subtitle)
	}
	drawLegend(c, fs, 40, 126, r.Series)
	c.card(24, 154, raceW-24, raceH-16, 16)
	drawLines(c, fs, box{l: 102, t: 186, r: raceW - 228, b: raceH - 82}, lineSpec{
		series: r.Series,
		xMax:   r.Games,
		xTitle: "игры",
		labels: true,
	})
	return c.png()
}

func itoa(n int) string { return strconv.Itoa(n) }
