package chart

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"sync"
	"unicode/utf8"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Every picture is drawn at ss times its final size and scaled down, which
// smooths lines and text without an anti-aliasing rasterizer. Nothing touches
// the disk: a render lives in memory until its PNG bytes are sent.
const ss = 2

// Design tokens derived from design-system/sudoku-league/MASTER.md (light mode,
// Data-Dense Dashboard: blue data + amber highlights, WCAG AA/AAA text contrast).
// The first three categorical slots remain distinct all-pairs, color-blind safe.
var (
	surface       = rgb(0xf8fafc) // canvas background (slate-50)
	cardBg        = rgb(0xffffff) // elevated card surface
	cardBorder    = rgb(0xdbeafe) // primary card outline (blue-100)
	dividerColor  = rgb(0xe2e8f0) // subtle structural divider (slate-200)
	inkMain       = rgb(0x0f172a) // primary text (slate-900, 17.5:1 on white)
	inkHeading    = rgb(0x1e3a8a) // section/accent heading (blue-900, 10.4:1 on white)
	inkMuted      = rgb(0x475569) // secondary/meta text (slate-600, 7.0:1 on white)
	gridColor     = rgb(0xe2e8f0) // plot grid lines (slate-200)
	goalColor     = rgb(0x94a3b8) // dashed target/goal line (slate-400)
	accentPrimary = rgb(0x1e40af) // brand accent bar / primary highlight (blue-800)
	accentAmber   = rgb(0xd97706) // warm amber highlight (amber-600)
	pillBg        = rgb(0xeff6ff) // soft blue badge fill
	pillBorder    = rgb(0xbfdbfe) // soft blue badge outline
	pillAmberBg   = rgb(0xfef3c7) // warm amber highlight pill fill
	pillAmberInk  = rgb(0x92400e) // amber-800 text on amber pill (7.2:1)
	rowAltBg      = rgb(0xf8fafc) // subtle alternating table row tint
	slots         = []color.RGBA{
		rgb(0x2563eb), rgb(0xea580c), rgb(0x059669), rgb(0xd97706),
		rgb(0xdb2777), rgb(0x16a34a), rgb(0x7c3aed), rgb(0xdc2626),
	}
)

func slot(i int) color.RGBA { return slots[i%len(slots)] }

func rgb(v uint32) color.RGBA {
	return color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}
}

// The fonts are parsed once per process; faces are cheap and not safe for
// concurrent use, so every render makes its own.
var (
	fontsOnce           sync.Once
	fontRegular, fontBd *opentype.Font
	fontsErr            error
)

func loadFonts() error {
	fontsOnce.Do(func() {
		if fontRegular, fontsErr = opentype.Parse(goregular.TTF); fontsErr != nil {
			return
		}
		fontBd, fontsErr = opentype.Parse(gobold.TTF)
	})
	return fontsErr
}

// faces holds the sizes one render needs, created on first use.
type faces struct{ m map[[2]int]font.Face }

func newFaces() (*faces, error) {
	if err := loadFonts(); err != nil {
		return nil, err
	}
	return &faces{m: map[[2]int]font.Face{}}, nil
}

// get returns the regular (bold=false) or bold face at size final pixels.
func (f *faces) get(size int, bold bool) font.Face {
	k := [2]int{size, 0}
	src := fontRegular
	if bold {
		k[1], src = 1, fontBd
	}
	if fc, ok := f.m[k]; ok {
		return fc
	}
	fc, err := opentype.NewFace(src, &opentype.FaceOptions{Size: float64(size * ss), DPI: 72, Hinting: font.HintingFull})
	if err != nil { // a parsed font with a positive size cannot fail
		panic(err)
	}
	f.m[k] = fc
	return fc
}

func (f *faces) regular(size int) font.Face { return f.get(size, false) }
func (f *faces) bold(size int) font.Face    { return f.get(size, true) }

// canvas draws in final-pixel coordinates on a supersampled image.
type canvas struct {
	img  *image.RGBA
	w, h int
}

func newCanvas(w, h int) *canvas {
	c := &canvas{img: image.NewRGBA(image.Rect(0, 0, w*ss, h*ss)), w: w, h: h}
	c.rect(0, 0, float64(w), float64(h), surface)
	return c
}

func (c *canvas) set(x, y int, col color.RGBA) {
	if image.Pt(x, y).In(c.img.Rect) {
		c.img.SetRGBA(x, y, col)
	}
}

// blend mixes src over dst at opacity alpha in [0, 1].
func blend(dst, src color.RGBA, alpha float64) color.RGBA {
	inv := 1 - alpha
	return color.RGBA{
		R: uint8(math.Round(float64(dst.R)*inv + float64(src.R)*alpha)),
		G: uint8(math.Round(float64(dst.G)*inv + float64(src.G)*alpha)),
		B: uint8(math.Round(float64(dst.B)*inv + float64(src.B)*alpha)),
		A: 0xff,
	}
}

// blendPixel blends col onto (x, y) in supersampled pixel coordinates.
func (c *canvas) blendPixel(x, y int, col color.RGBA, alpha float64) {
	if !image.Pt(x, y).In(c.img.Rect) {
		return
	}
	c.img.SetRGBA(x, y, blend(c.img.RGBAAt(x, y), col, alpha))
}

// card draws an elevated white container with a subtle shadow and crisp border.
func (c *canvas) card(x0, y0, x1, y1, r float64) {
	c.cardTinted(x0, y0, x1, y1, r, cardBg, cardBorder)
}

// cardTinted draws an elevated rounded container with custom fill and border.
func (c *canvas) cardTinted(x0, y0, x1, y1, r float64, fill, border color.RGBA) {
	shadow := blend(surface, inkMain, 0.04)
	c.roundRect(x0, y0+3, x1, y1+3, r, shadow)
	c.roundRect(x0, y0, x1, y1, r, border)
	c.roundRect(x0+1.5, y0+1.5, x1-1.5, y1-1.5, math.Max(0, r-1.5), fill)
}

// pill draws a rounded badge starting at x (text baseline at y) and returns its width.
func (c *canvas) pill(f font.Face, x, y, padX, padY float64, fill, border, ink color.RGBA, label string) float64 {
	tw := measure(f, label)
	w := tw + padX*2
	asc := float64(f.Metrics().Ascent.Ceil()) / ss
	desc := float64(f.Metrics().Descent.Ceil()) / ss
	top := y - asc - padY
	bot := y + desc + padY
	r := (bot - top) / 2
	c.roundRect(x, top, x+w, bot, r, border)
	c.roundRect(x+1, top+1, x+w-1, bot-1, math.Max(0, r-1), fill)
	c.text(f, x+padX, y, ink, label)
	return w
}

// pillRight draws a right-aligned rounded badge ending at right (baseline at y).
func (c *canvas) pillRight(f font.Face, right, y, padX, padY float64, fill, border, ink color.RGBA, label string) float64 {
	w := measure(f, label) + padX*2
	return c.pill(f, right-w, y, padX, padY, fill, border, ink, label)
}

// areaUnder paints a soft translucent tint under a polyline (xs ascending) down to baseY.
func (c *canvas) areaUnder(xs, ys []float64, baseY float64, col color.RGBA, alpha float64) {
	if len(xs) < 2 || len(xs) != len(ys) {
		return
	}
	bot := int(math.Round(baseY * ss))
	for i := 0; i < len(xs)-1; i++ {
		x0, x1 := xs[i]*ss, xs[i+1]*ss
		y0, y1 := ys[i]*ss, ys[i+1]*ss
		if x1 <= x0 {
			continue
		}
		startX := int(math.Ceil(x0))
		endX := int(math.Floor(x1))
		for px := startX; px <= endX; px++ {
			t := (float64(px) - x0) / (x1 - x0)
			topY := int(math.Round(y0 + (y1-y0)*t))
			span := float64(max(bot-topY, 1))
			for py := topY; py < bot; py++ {
				// Gentle vertical fade from alpha at the line to 0.01 at the baseline.
				fade := alpha * (1 - 0.85*float64(py-topY)/span)
				c.blendPixel(px, py, col, fade)
			}
		}
	}
}

// contrastRatio computes the WCAG 2.1 contrast ratio between two opaque colors.
func contrastRatio(a, b color.RGBA) float64 {
	lum := func(c color.RGBA) float64 {
		lin := func(u uint8) float64 {
			v := float64(u) / 255
			if v <= 0.03928 {
				return v / 12.92
			}
			return math.Pow((v+0.055)/1.055, 2.4)
		}
		return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
	}
	la, lb := lum(a), lum(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// rect fills the box from (x0, y0) to (x1, y1).
func (c *canvas) rect(x0, y0, x1, y1 float64, col color.RGBA) {
	r := image.Rect(int(x0*ss), int(y0*ss), int(math.Ceil(x1*ss)), int(math.Ceil(y1*ss)))
	xdraw.Draw(c.img, r, image.NewUniform(col), image.Point{}, xdraw.Src)
}

// roundRect fills a box with corners of radius r.
func (c *canvas) roundRect(x0, y0, x1, y1, r float64, col color.RGBA) {
	r = math.Min(r, math.Min(x1-x0, y1-y0)/2)
	c.rect(x0+r, y0, x1-r, y1, col)
	c.rect(x0, y0+r, x1, y1-r, col)
	for _, p := range [][2]float64{{x0 + r, y0 + r}, {x1 - r, y0 + r}, {x0 + r, y1 - r}, {x1 - r, y1 - r}} {
		c.disc(p[0], p[1], r, col)
	}
}

// disc fills a circle of radius r centred at (x, y).
func (c *canvas) disc(x, y, r float64, col color.RGBA) {
	cx, cy, rr := x*ss, y*ss, r*ss
	for py := int(cy - rr); py <= int(cy+rr)+1; py++ {
		for px := int(cx - rr); px <= int(cx+rr)+1; px++ {
			dx, dy := float64(px)+0.5-cx, float64(py)+0.5-cy
			if dx*dx+dy*dy <= rr*rr {
				c.set(px, py, col)
			}
		}
	}
}

// line strokes a segment w wide with round caps, so joints stay smooth.
func (c *canvas) line(x0, y0, x1, y1, w float64, col color.RGBA) {
	steps := int(math.Hypot(x1-x0, y1-y0)*ss) + 1
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		c.disc(x0+(x1-x0)*t, y0+(y1-y0)*t, w/2, col)
	}
}

func (c *canvas) hline(x0, x1, y, w float64, col color.RGBA) {
	c.rect(x0, y-w/2, x1, y+w/2, col)
}

func (c *canvas) dashed(x0, x1, y, w float64, col color.RGBA) {
	const dash, gap = 12, 8
	for x := x0; x < x1; x += dash + gap {
		c.hline(x, math.Min(x+dash, x1), y, w, col)
	}
}

// text draws s with its baseline at (x, y).
func (c *canvas) text(f font.Face, x, y float64, col color.RGBA, s string) {
	d := font.Drawer{Dst: c.img, Src: image.NewUniform(col), Face: f,
		Dot: fixed.P(int(x*ss), int(y*ss))}
	d.DrawString(s)
}

// textRight draws s ending at x.
func (c *canvas) textRight(f font.Face, x, y float64, col color.RGBA, s string) {
	c.text(f, x-measure(f, s), y, col, s)
}

// textCenter draws s centred on x.
func (c *canvas) textCenter(f font.Face, x, y float64, col color.RGBA, s string) {
	c.text(f, x-measure(f, s)/2, y, col, s)
}

// measure is s's advance width in final pixels.
func measure(f font.Face, s string) float64 {
	return float64(font.MeasureString(f, s).Ceil()) / ss
}

// png scales the supersampled image down to the final size and encodes it.
func (c *canvas) png() ([]byte, error) {
	out := image.NewRGBA(image.Rect(0, 0, c.w, c.h))
	xdraw.CatmullRom.Scale(out, out.Bounds(), c.img, c.img.Bounds(), xdraw.Src, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// drawable keeps the runes of s that f has a glyph for (gofont has no emoji)
// and squeezes the gaps left behind into single spaces.
func drawable(f *opentype.Font, s string) string {
	var buf sfnt.Buffer
	out := strings.Map(func(r rune) rune {
		if i, err := f.GlyphIndex(&buf, r); err != nil || i == 0 {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(out), " ")
}

// clip cuts s to at most n runes, marking a cut with "…".
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// niceStep picks a 1/2/5×10ⁿ step that splits span into at most n parts.
func niceStep(span, n int) int {
	if span <= 0 {
		return 1
	}
	for mag := 1; ; mag *= 10 {
		for _, m := range []int{1, 2, 5} {
			if s := m * mag; span/s <= n {
				return s
			}
		}
	}
}
