package ui

import (
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"
)

// The palette of the cutekit web dashboard.
var (
	colBg       = tcell.NewHexColor(0x1a1620)
	colBg2      = tcell.NewHexColor(0x211d2a)
	colBg3      = tcell.NewHexColor(0x271f32)
	colBg4      = tcell.NewHexColor(0x2e2840)
	colBorder   = tcell.NewHexColor(0x362e48)
	colPink     = tcell.NewHexColor(0xf0a8c8)
	colAccent   = tcell.NewHexColor(0xe896b8)
	colPink3    = tcell.NewHexColor(0x2d1e2a)
	colPinkBtn  = tcell.NewHexColor(0xc86090)
	colLav      = tcell.NewHexColor(0xc8b4f0)
	colLavDeep  = tcell.NewHexColor(0x7860a8)
	colLav3     = tcell.NewHexColor(0x221a35)
	colMint     = tcell.NewHexColor(0x96d8bc)
	colMintDeep = tcell.NewHexColor(0x80c8a8)
	colMint3    = tcell.NewHexColor(0x162620)
	colMintBtn  = tcell.NewHexColor(0x50a880)
	colPeach    = tcell.NewHexColor(0xf8c4a0)
	colPeach3   = tcell.NewHexColor(0x2a1e16)
	colSky      = tcell.NewHexColor(0x96c8f0)
	colSky3     = tcell.NewHexColor(0x101e2c)
	colRed      = tcell.NewHexColor(0xe08090)
	colRedBtn   = tcell.NewHexColor(0xa84860)
	colRed3     = tcell.NewHexColor(0x2a1418)
	colCard     = tcell.NewHexColor(0x241e2f)
	colStripe   = tcell.NewHexColor(0x282135)
	colHead     = tcell.NewHexColor(0x2c253b)
	colText     = tcell.NewHexColor(0xd8c8e8)
	colDim      = tcell.NewHexColor(0x7a6888)
	colSoft     = tcell.NewHexColor(0xa090b8)
	colWhite    = tcell.NewHexColor(0xffffff)
)

// fg colors text and leaves whatever background is underneath.
func fg(color tcell.Color) tcell.Style {
	return tcell.StyleDefault.Foreground(color)
}

func bold(color tcell.Color) tcell.Style { return fg(color).Bold(true) }

// mix blends from a towards b; t runs from 0 to 1.
func mix(a, b tcell.Color, t float64) tcell.Color {
	t = min(1, max(0, t))
	ar, ag, ab := a.RGB()
	br, bg, bb := b.RGB()
	channel := func(x, y int32) int32 { return x + int32(float64(y-x)*t) }
	return tcell.NewRGBColor(channel(ar, br), channel(ag, bg), channel(ab, bb))
}

// badgeColors pairs a text color with its background.
type badgeColors struct{ fg, bg tcell.Color }

var (
	badgePink  = badgeColors{colPink, colPink3}
	badgeLav   = badgeColors{colLav, colLav3}
	badgeMint  = badgeColors{colMint, colMint3}
	badgePeach = badgeColors{colPeach, colPeach3}
	badgeSky   = badgeColors{colSky, colSky3}
	badgeRed   = badgeColors{colRed, colRed3}
)

type cell struct {
	text  string // one grapheme; empty right of a wide one
	style tcell.Style
	blank bool // never drawn on, so the backdrop may decorate it
}

// canvas is a page that grows downwards as it is drawn on.
type canvas struct {
	width int
	back  tcell.Color // the color of everything not drawn on
	flat  bool        // no soft gradients, for terminals with few colors
	rows  [][]cell
}

func newCanvas(width int) *canvas { return &canvas{width: width, back: colBg} }

func (c *canvas) height() int { return len(c.rows) }

func (c *canvas) grow(height int) {
	for len(c.rows) < height {
		row := make([]cell, c.width)
		for i := range row {
			row[i] = cell{" ", fg(colText).Background(c.back), true}
		}
		c.rows = append(c.rows, row)
	}
}

func textWidth(s string) int { return uniseg.StringWidth(s) }

// clip shortens s to the width, marking the cut with an ellipsis.
func clip(s string, width int) string {
	if textWidth(s) <= width {
		return s
	}
	if width <= 0 {
		return ""
	}
	out, used, state := "", 0, -1
	for s != "" {
		var cluster string
		var w int
		cluster, s, w, state = uniseg.FirstGraphemeClusterInString(s, state)
		if used+w > width-1 {
			break
		}
		out += cluster
		used += w
	}
	return out + "…"
}

// text draws s from (x, y), at most limit cells wide, and returns the width
// used. A style without a background keeps the one already there.
func (c *canvas) text(x, y int, s string, style tcell.Style, limit int) int {
	if y < 0 {
		return 0
	}
	limit = min(limit, c.width-x)
	if limit <= 0 {
		return 0
	}
	c.grow(y + 1)
	s = clip(s, limit)
	_, back, _ := style.Decompose()
	used, state := 0, -1
	for s != "" {
		var cluster string
		var w int
		cluster, s, w, state = uniseg.FirstGraphemeClusterInString(s, state)
		// Control characters from untrusted text must not reach the terminal.
		if w == 0 || cluster[0] < 0x20 || cluster[0] == 0x7f {
			continue
		}
		if x+used >= 0 && x+used+w <= c.width {
			drawn := style
			if back == tcell.ColorDefault {
				drawn = style.Background(c.backAt(x+used, y))
			}
			c.rows[y][x+used] = cell{text: cluster, style: drawn}
			for i := 1; i < w; i++ {
				c.rows[y][x+used+i] = cell{style: drawn}
			}
		}
		used += w
	}
	return used
}

func (c *canvas) backAt(x, y int) tcell.Color {
	_, back, _ := c.rows[y][x].style.Decompose()
	return back
}

// textRight draws s so that it ends just before column right.
func (c *canvas) textRight(right, y int, s string, style tcell.Style) int {
	w := textWidth(s)
	c.text(right-w, y, s, style, w)
	return w
}

func (c *canvas) textCenter(x, y, width int, s string, style tcell.Style) {
	s = clip(s, width)
	c.text(x+(width-textWidth(s))/2, y, s, style, width)
}

// paint recolors the background of a rectangle, keeping the text on it.
func (c *canvas) paint(x, y, width, height int, color tcell.Color) {
	c.grow(y + height)
	for row := max(0, y); row < y+height; row++ {
		for col := max(0, x); col < min(c.width, x+width); col++ {
			target := &c.rows[row][col]
			target.style = target.style.Background(color)
			target.blank = false
		}
	}
}

// pill draws a label on a colored strip with rounded ends and returns its width.
func (c *canvas) pill(x, y int, label string, style tcell.Style, back tcell.Color, limit int) int {
	limit = min(limit, c.width-x)
	if limit < 3 {
		return 0
	}
	label = clip(label, limit-2)
	width := textWidth(label)
	c.text(x, y, "▐", fg(back), 1)
	c.text(x+1, y, label, style.Background(back), width)
	c.text(x+1+width, y, "▌", fg(back), 1)
	return width + 2
}

// badge draws a small colored pill and returns its width.
func (c *canvas) badge(x, y int, label string, colors badgeColors, limit int) int {
	return c.pill(x, y, label, bold(colors.fg), colors.bg, limit)
}

func (c *canvas) line(x, y, width int, color tcell.Color) {
	for i := range width {
		c.text(x+i, y, "─", fg(color), 1)
	}
}

// fadeLine is a line that dissolves into the background towards its end.
func (c *canvas) fadeLine(x, y, width int, color tcell.Color) {
	for i := range width {
		t := float64(i) / float64(width)
		c.text(x+i, y, "─", fg(mix(color, c.back, t*t)), 1)
	}
}

// box draws a rounded frame.
func (c *canvas) box(x, y, width, height int, color tcell.Color) {
	if width < 2 || height < 2 {
		return
	}
	c.grow(y + height)
	style := fg(color)
	c.line(x+1, y, width-2, color)
	c.line(x+1, y+height-1, width-2, color)
	for row := y + 1; row < y+height-1; row++ {
		c.text(x, row, "│", style, 1)
		c.text(x+width-1, row, "│", style, 1)
	}
	c.text(x, y, "╭", style, 1)
	c.text(x+width-1, y, "╮", style, 1)
	c.text(x, y+height-1, "╰", style, 1)
	c.text(x+width-1, y+height-1, "╯", style, 1)
}

// soft fills a block with half a cell of margin above and below, which reads as
// padding. A single row becomes a pill, with the margin at its ends instead.
func (c *canvas) soft(x, y, width, height int, color func(col, row int) tcell.Color) {
	if width < 2 || height < 1 {
		return
	}
	c.grow(y + height)
	for row := y; row < y+height; row++ {
		for col := x; col < x+width; col++ {
			glyph := " "
			switch {
			case height == 1 && col == x:
				glyph = "▐"
			case height == 1 && col == x+width-1:
				glyph = "▌"
			case height > 1 && row == y:
				glyph = "▄"
			case height > 1 && row == y+height-1:
				glyph = "▀"
			}
			style := fg(color(col, row))
			if glyph == " " {
				style = fg(colText).Background(color(col, row))
			}
			c.text(col, row, glyph, style, 1)
		}
	}
}

// card draws a filled panel. With few colors the fill would round to the page's
// own color, so there the panel is framed instead.
func (c *canvas) card(x, y, width, height int) {
	if c.flat {
		c.box(x, y, width, height, colBorder)
		return
	}
	c.soft(x, y, width, height, func(int, int) tcell.Color { return colCard })
}

// glowCard is a card with its top right corner tinted, fading out from there.
func (c *canvas) glowCard(x, y, width, height int, color tcell.Color) {
	if c.flat {
		c.card(x, y, width, height)
		return
	}
	const reachX, reachY, strength = 22.0, 7.0, 0.17
	c.soft(x, y, width, height, func(col, row int) tcell.Color {
		dx, dy := float64(x+width-1-col)/reachX, float64(row-y)/reachY
		return mix(colCard, color, strength*max(0, 1-(dx*dx+dy*dy)))
	})
}

// head gives the first rows of a card the color of a title bar.
func (c *canvas) head(x, y, width, rows int) {
	if c.flat {
		return
	}
	for col := x; col < x+width; col++ {
		c.text(col, y, "▄", fg(colHead), 1)
	}
	c.paint(x, y+1, width, rows-1, colHead)
}

// bar draws a progress line: part is the share done, good the share that passed.
// Each filled stretch brightens towards its end.
func (c *canvas) bar(x, y, width int, good, part float64, goodColor, partColor tcell.Color) {
	cells := func(ratio float64) int {
		return int(min(1, max(0, ratio))*float64(width) + 0.5)
	}
	g, p := cells(good), cells(part)
	if good > 0 {
		g = max(g, 1)
	}
	p = max(p, g)
	for i := range width {
		color := colBorder
		if i < g {
			color = mix(colMintBtn, goodColor, float64(i+1)/float64(g))
		} else if i < p {
			color = mix(colLavDeep, partColor, float64(i-g+1)/float64(p-g))
		}
		c.text(x+i, y, "━", fg(color), 1)
	}
}
