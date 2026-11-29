package ui

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gdamore/tcell/v2"
)

// Four redraws a second pace the counters; keys and clicks redraw at once.
const frame = 250 * time.Millisecond

// Start takes over the terminal until the user quits. A run still going is
// stopped and saves what it found before Start returns its summary.
func Start(app *App) (string, error) {
	screen, err := newScreen()
	if err != nil {
		return "", fmt.Errorf("failed to open the terminal: %w", err)
	}
	if err := screen.Init(); err != nil {
		return "", fmt.Errorf("failed to open the terminal: %w", err)
	}
	restored := false
	restore := func() {
		if !restored {
			restored = true
			screen.Fini()
		}
	}
	defer restore()

	screen.SetTitle("cutekit proxy")
	screen.SetStyle(fg(colText).Background(colBg))
	app.flat = screen.Colors() < 1<<24
	screen.EnableMouse(tcell.MouseButtonEvents)

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)

	events := make(chan tcell.Event, 64)
	quit := make(chan struct{})
	defer close(quit)
	go screen.ChannelEvents(events, quit)

	ticker := time.NewTicker(frame)
	defer ticker.Stop()

	app.Draw(screen)
	for !app.Done() {
		select {
		case event, ok := <-events:
			if !ok {
				app.quit = true
				continue
			}
			if _, resized := event.(*tcell.EventResize); resized {
				screen.Sync()
			}
			app.Handle(event)
			// Drain what is already waiting before drawing once.
			for len(events) > 0 && !app.Done() {
				app.Handle(<-events)
			}
		case <-ticker.C:
			app.Tick()
		case <-signals:
			app.quit = true
		}
		if !app.Done() {
			app.Draw(screen)
		}
	}

	run := app.Run()
	if run != nil && app.running() {
		run.Stop()
	}
	restore()
	if run == nil {
		return "", nil
	}
	if app.running() {
		fmt.Println("Saving the working proxies…")
	}
	run.Wait()
	snapshot := run.Snapshot()
	return snapshot.Summary, snapshot.Err
}
