package ui

import "strings"

// A 3x5 pixel font, standing in for the Silkscreen font of the web dashboard.
var glyphs = map[rune]string{
	'0': "### #.# #.# #.# ###",
	'1': ".#. ##. .#. .#. ###",
	'2': "### ..# ### #.. ###",
	'3': "### ..# ### ..# ###",
	'4': "#.# #.# ### ..# ..#",
	'5': "### #.. ### ..# ###",
	'6': "### #.. ### #.# ###",
	'7': "### ..# ..# ..# ..#",
	'8': "### #.# ### #.# ###",
	'9': "### #.# ### ..# ###",
	'c': "### #.. #.. #.. ###",
	'e': "### #.. ##. #.. ###",
	'i': "### .#. .#. .#. ###",
	'k': "#.# #.# ##. #.# #.#",
	'o': "### #.# #.# #.# ###",
	'p': "### #.# ### #.. #..",
	'r': "##. #.# ##. #.# #.#",
	't': "### .#. .#. .#. .#.",
	'u': "#.# #.# #.# #.# ###",
	'x': "#.# #.# .#. #.# #.#",
	'y': "#.# #.# .#. .#. .#.",
	',': ". . . # #",
	'—': "... ... ### ... ...",
	' ': ".. .. .. .. ..",
}

// pixelLines draws text as 3 terminal rows, or returns nil if a character has no glyph.
func pixelLines(text string) []string {
	var rows [6][]byte
	for i, r := range strings.ToLower(text) {
		glyph, ok := glyphs[r]
		if !ok {
			return nil
		}
		parts := strings.Fields(glyph)
		for y := range rows {
			if i > 0 {
				rows[y] = append(rows[y], '.')
			}
			if y < len(parts) {
				rows[y] = append(rows[y], parts[y]...)
			} else {
				rows[y] = append(rows[y], strings.Repeat(".", len(parts[0]))...)
			}
		}
	}

	lines := make([]string, 3)
	for line := range lines {
		var b strings.Builder
		top, bottom := rows[2*line], rows[2*line+1]
		for x := range top {
			switch {
			case top[x] == '#' && bottom[x] == '#':
				b.WriteString("█")
			case top[x] == '#':
				b.WriteString("▀")
			case bottom[x] == '#':
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		lines[line] = b.String()
	}
	return lines
}
