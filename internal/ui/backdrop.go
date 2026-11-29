package ui

import (
	"math"

	"github.com/gdamore/tcell/v2"
)

// A terminal cell is about twice as tall as it is wide.
const cellAspect = 2.0

// blob is a soft spot of color behind the page. Its position is a share of the
// window, so it stays put while the page scrolls.
type blob struct {
	x, y     float64
	radius   float64 // in cell widths
	strength float64
	color    tcell.Color
}

var blobs = []blob{
	{x: 0.92, y: 0.04, radius: 54, strength: 0.17, color: colAccent},
	{x: 0.04, y: 0.80, radius: 48, strength: 0.15, color: colLav},
	{x: 0.82, y: 0.62, radius: 36, strength: 0.10, color: colMintDeep},
}

var dotColor = mix(colBg, colBorder, 0.95)

// backdrop is the color behind the page at a spot of the window.
func backdrop(col, row, width, height int) tcell.Color {
	color := colBg
	for _, b := range blobs {
		dx := float64(col) - b.x*float64(width)
		dy := (float64(row) - b.y*float64(height)) * cellAspect
		fade := 1 - math.Hypot(dx, dy)/b.radius
		if fade > 0 {
			// Eased at both ends, so that no edge shows.
			color = mix(color, b.color, b.strength*fade*fade*(3-2*fade))
		}
	}
	return color
}

// decorate lays the dot grid and the color blobs of the web dashboard behind a
// cell of the page. Dots keep clear of text, where they would read as
// punctuation.
func decorate(row []cell, col, screenRow, width, height int) cell {
	c := row[col]
	_, back, _ := c.style.Decompose()
	if back != colBg {
		return c
	}
	c.style = c.style.Background(backdrop(col, screenRow, width, height))
	clear := func(i int) bool { return i < 0 || i >= len(row) || row[i].blank }
	if c.blank && col%4 == 2 && screenRow%2 == 0 && clear(col-1) && clear(col+1) {
		c.text = "·"
		c.style = c.style.Foreground(dotColor)
	}
	return c
}
