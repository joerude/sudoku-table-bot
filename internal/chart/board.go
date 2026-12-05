package chart

// Board is a sudoku's starting position for the picture posted at game start.
type Board struct {
	Code  string    // usdoku room code, e.g. "QWER"
	Tag   string    // e.g. "Easy · Original"
	Cells [9][9]int // 0 = empty
}

const (
	boardCell = 72.0
	boardPad  = 40.0
	boardHead = 120.0
	boardW    = boardPad*2 + boardCell*9
)

// boxShade tints every other 3×3 box so the boxes read at a glance; cell lines
// are a step darker than gridColor so they still show on the tint.
var (
	boxShade  = rgb(0xf1f5f9) // slate-100 alternating 3x3 tint
	cellLines = rgb(0xcbd5e1) // slate-300 inner cell lines
)

// RenderBoard draws the grid with its givens, headed by the room code.
func RenderBoard(b Board) ([]byte, error) {
	fs, err := newFaces()
	if err != nil {
		return nil, err
	}
	h := boardHead + boardCell*9 + boardPad
	c := newCanvas(int(boardW), int(h))
	c.rect(0, 0, boardW, 6, accentPrimary)

	c.text(fs.bold(50), boardPad, 78, inkHeading, b.Code)
	if b.Tag != "" {
		c.pillRight(fs.bold(22), boardW-boardPad, 72, 16, 7, pillBg, pillBorder, inkHeading, b.Tag)
	}

	x0, y0 := boardPad, boardHead
	end := boardCell * 9
	c.card(x0-10, y0-10, x0+end+10, y0+end+10, 12)
	c.rect(x0, y0, x0+end, y0+end, cardBg)
	for r := 0; r < 9; r++ {
		for col := 0; col < 9; col++ {
			if (r/3+col/3)%2 == 1 {
				x, y := x0+float64(col)*boardCell, y0+float64(r)*boardCell
				c.rect(x, y, x+boardCell, y+boardCell, boxShade)
			}
		}
	}
	for i := 0; i <= 9; i++ {
		w, col := 1.5, cellLines
		if i%3 == 0 {
			w, col = 3.5, inkHeading
		}
		p := float64(i) * boardCell
		c.rect(x0+p-w/2, y0-w/2, x0+p+w/2, y0+end+w/2, col) // vertical
		c.hline(x0-w/2, x0+end+w/2, y0+p, w, col)
	}

	digit := fs.bold(40)
	for r, row := range b.Cells {
		for col, v := range row {
			if v < 1 || v > 9 {
				continue
			}
			cx := x0 + (float64(col)+0.5)*boardCell
			cy := y0 + (float64(r)+0.5)*boardCell
			c.textCenter(digit, cx, cy+14, inkMain, itoa(v)) // cap height of 40px Go Bold ≈ 28
		}
	}
	return c.png()
}
