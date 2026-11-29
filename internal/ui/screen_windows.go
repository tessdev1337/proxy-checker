package ui

import (
	"os"

	"github.com/gdamore/tcell/v2"
	"golang.org/x/term"
)

// windowSized reports the size of the visible window. tcell starts with the size
// of the console's scrollback buffer instead, which in the classic console is
// 9001 rows: the first frames would be drawn far below the window.
type windowSized struct{ tcell.Tty }

func (t windowSized) WindowSize() (tcell.WindowSize, error) {
	if width, height, err := term.GetSize(int(os.Stdout.Fd())); err == nil && width > 0 && height > 0 {
		return tcell.WindowSize{Width: width, Height: height}, nil
	}
	return t.Tty.WindowSize()
}

func newScreen() (tcell.Screen, error) {
	tty, err := tcell.NewDevTty()
	if err != nil {
		return tcell.NewScreen()
	}
	return tcell.NewTerminfoScreenFromTty(windowSized{tty})
}
