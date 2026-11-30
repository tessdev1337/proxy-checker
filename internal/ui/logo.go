package ui

import "github.com/gdamore/tcell/v2"

// The cutekit cat, 14×10 pixels. Two pixels share one cell, drawn with half
// blocks, so it takes 14 columns and 5 rows. "." is see-through.
var catSprite = [...]string{
	".P..........P.",
	".PP........PP.",
	".PLP.....FPLP.",
	".PLLPPPPFcFLP.",
	"PPPPPPPPPFPPPP",
	"PPMMWPPPPMMWPP",
	"lPMMMPPPPMMMPl",
	"lPPPPPDDPPPPPl",
	".PPPPDPPDPPPP.",
	"..LLLLLLLLLL..",
}

var catColors = map[byte]tcell.Color{
	'P': colPink,
	'L': colLav,
	'l': colLav,
	'M': colMint,
	'W': tcell.NewHexColor(0xe6fff5),
	'D': colBg,
	'F': tcell.NewHexColor(0xffd6ea),
	'c': colAccent,
}

const (
	catWidth = len("..............")
	catRows  = len(catSprite) / 2
)

// drawCat paints the logo with its top left corner at (x, y).
func (c *canvas) drawCat(x, y int) {
	c.grow(y + catRows)
	for row := 0; row < catRows; row++ {
		top, bottom := catSprite[2*row], catSprite[2*row+1]
		for col := 0; col < catWidth; col++ {
			if x+col < 0 || x+col >= c.width {
				continue
			}
			up, okUp := catColors[top[col]]
			down, okDown := catColors[bottom[col]]
			back := c.backAt(x+col, y+row)
			switch {
			case okUp && okDown:
				c.text(x+col, y+row, "▀", fg(up).Background(down), 1)
			case okUp:
				c.text(x+col, y+row, "▀", fg(up).Background(back), 1)
			case okDown:
				c.text(x+col, y+row, "▄", fg(down).Background(back), 1)
			}
		}
	}
}
