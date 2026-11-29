package ui

import (
	"strings"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"
)

type rect struct{ x, y, w, h int }

func (r rect) contains(x, y int) bool {
	return x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h
}

// control names the things that take focus, in Tab order.
type control int

const (
	ctlThreads control = iota
	ctlToggle
	ctlReload
	ctlSources
	ctlQuery
	ctlProtocol
	ctlLimit
	ctlSearch
	ctlExport
	ctlResults
)

// textInput is a one-line editor.
type textInput struct {
	value       []rune
	cursor      int
	offset      int
	digits      bool
	maxLength   int
	placeholder string
}

func newInput(value string, digits bool, maxLength int, placeholder string) textInput {
	return textInput{
		value: []rune(value), cursor: len([]rune(value)),
		digits: digits, maxLength: maxLength, placeholder: placeholder,
	}
}

func (t *textInput) String() string { return string(t.value) }

// key applies an editing key and reports whether it was one.
func (t *textInput) key(ev *tcell.EventKey) bool {
	switch ev.Key() {
	case tcell.KeyRune:
		r := ev.Rune()
		if (t.digits && !unicode.IsDigit(r)) || !unicode.IsPrint(r) || len(t.value) >= t.maxLength {
			return true
		}
		t.value = append(t.value[:t.cursor], append([]rune{r}, t.value[t.cursor:]...)...)
		t.cursor++
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		if t.cursor > 0 {
			t.value = append(t.value[:t.cursor-1], t.value[t.cursor:]...)
			t.cursor--
		}
	case tcell.KeyDelete:
		if t.cursor < len(t.value) {
			t.value = append(t.value[:t.cursor], t.value[t.cursor+1:]...)
		}
	case tcell.KeyCtrlU:
		t.value, t.cursor = nil, 0
	case tcell.KeyLeft:
		t.cursor = max(0, t.cursor-1)
	case tcell.KeyRight:
		t.cursor = min(len(t.value), t.cursor+1)
	case tcell.KeyHome:
		t.cursor = 0
	case tcell.KeyEnd:
		t.cursor = len(t.value)
	default:
		return false
	}
	return true
}

// draw renders the 3-row input box and returns where the cursor belongs.
func (t *textInput) draw(c *canvas, r rect, focused, disabled bool) (int, int) {
	border := colBorder
	if focused {
		border = colAccent
	}
	c.box(r.x, r.y, r.w, 3, border)
	inner := max(1, r.w-4)

	t.offset = min(t.offset, t.cursor)
	for t.offset < t.cursor && textWidth(string(t.value[t.offset:t.cursor])) >= inner {
		t.offset++
	}
	switch {
	case len(t.value) == 0:
		c.text(r.x+2, r.y+1, t.placeholder, fg(colDim), inner)
	default:
		style := fg(colText)
		if disabled {
			style = fg(colDim)
		}
		shown := string(t.value[t.offset:])
		for textWidth(shown) > inner {
			runes := []rune(shown)
			shown = string(runes[:len(runes)-1])
		}
		c.text(r.x+2, r.y+1, shown, style, inner)
	}
	return r.x + 2 + textWidth(string(t.value[t.offset:t.cursor])), r.y + 1
}

// gradient runs from one color on the left to another on the right.
type gradient struct{ from, to tcell.Color }

var (
	pinkButton  = gradient{colPinkBtn, colAccent}
	mintButton  = gradient{colMintBtn, colMintDeep}
	stopButton  = gradient{colRedBtn, colRed}
	ghostButton = gradient{colBg4, colBg4}
)

// button draws a rounded gradient shape with a centered label.
func button(c *canvas, r rect, label string, text tcell.Color, g gradient, focused bool) {
	if r.w < 3 {
		return
	}
	if focused {
		g = gradient{lighten(g.from), lighten(g.to)}
	}
	at := func(col, _ int) tcell.Color { return mix(g.from, g.to, float64(col-r.x)/float64(r.w-1)) }
	c.soft(r.x, r.y, r.w, r.h, at)
	label = clip(label, r.w-2)
	x, y := r.x+(r.w-textWidth(label))/2, r.y+r.h/2
	for state := -1; label != ""; {
		var cluster string
		var width int
		cluster, label, width, state = uniseg.FirstGraphemeClusterInString(label, state)
		x += c.text(x, y, cluster, bold(text).Background(at(x, y)), width)
	}
}

func lighten(color tcell.Color) tcell.Color { return mix(color, colWhite, 0.22) }

// value is the content of one table cell.
type value struct {
	text  string
	style tcell.Style
	dot   bool // marked with a colored dot, for kinds and states
}

func plain(text string, color tcell.Color) value { return value{text: text, style: fg(color)} }

func strong(text string, color tcell.Color) value { return value{text: text, style: bold(color)} }

// tagged is a table's badge: filled pills would run together between rows.
func tagged(text string, colors badgeColors) value {
	return value{text: text, style: bold(colors.fg), dot: true}
}

type column struct {
	title  string
	weight int
}

// table draws a header and the rows from first on, filling the width. Every
// other row is shaded.
func table(c *canvas, x, y, width int, columns []column, rows [][]value, first, visible int) {
	total := 0
	for _, col := range columns {
		total += col.weight
	}
	usable := width - len(columns)*2
	widths := make([]int, len(columns))
	for i, col := range columns {
		widths[i] = max(1, usable*col.weight/total)
	}

	cx := x + 1
	for i, col := range columns {
		c.text(cx, y, strings.ToUpper(col.title), bold(colDim), widths[i])
		cx += widths[i] + 2
	}
	for line := 0; line < visible && first+line < len(rows); line++ {
		if line%2 == 0 && !c.flat {
			c.paint(x, y+1+line, width, 1, colStripe)
		}
		cx = x + 1
		for i, v := range rows[first+line] {
			text, space := v.text, widths[i]
			if v.dot {
				used := c.text(cx, y+1+line, "● ", v.style, space)
				c.text(cx+used, y+1+line, text, v.style, space-used)
			} else {
				c.text(cx, y+1+line, text, v.style, space)
			}
			cx += widths[i] + 2
		}
	}
}

// panelBox draws a filled panel with a title bar and returns the first content row.
func panelBox(c *canvas, r rect, title string) int {
	c.card(r.x, r.y, r.w, r.h)
	c.head(r.x, r.y, r.w, 3)
	if c.flat {
		c.line(r.x+1, r.y+2, r.w-2, colBorder)
	}
	c.text(r.x+3, r.y+1, title, bold(colSoft), r.w-5)
	return r.y + 3
}

func emptyState(c *canvas, x, y, width, height int, icon, message string) {
	top := y + max(0, (height-2)/2)
	c.textCenter(x, top, width, icon, fg(colDim))
	c.textCenter(x, top+1, width, message, fg(colDim))
}

// sectionTitle draws "✨ OVERVIEW ─────", the line fading out.
func sectionTitle(c *canvas, x, y, width int, icon, title string) {
	used := c.text(x, y, icon+" "+strings.ToUpper(title)+" ", bold(colDim), width)
	c.fadeLine(x+used, y, width-used, colBorder)
}

// wrap breaks text into lines of at most width cells.
func wrap(text string, width int) []string {
	if width < 1 {
		return nil
	}
	var lines []string
	line, used := strings.Builder{}, 0
	for _, r := range text {
		w := textWidth(string(r))
		if r == '\n' || used+w > width {
			lines = append(lines, line.String())
			line.Reset()
			used = 0
			if r == '\n' {
				continue
			}
		}
		line.WriteRune(r)
		used += w
	}
	return append(lines, line.String())
}
