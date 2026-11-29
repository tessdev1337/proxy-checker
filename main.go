// cutekit proxy scrapes proxy lists, checks every proxy and saves the working
// ones. In a terminal it shows a dashboard; otherwise it does one run and logs.
package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"

	"cutekit-proxy/internal/config"
	"cutekit-proxy/internal/engine"
	"cutekit-proxy/internal/ui"
)

func main() {
	if err := start(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func start() error {
	path := config.Path()
	cfg, warnings, err := config.Load(path)
	if err != nil {
		return err
	}

	// Under cron or with the output redirected there is nothing to draw on.
	if term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
		log := engine.NewLogger(nil)
		for _, warning := range warnings {
			log.Warnf("%s", warning)
		}
		summary, err := ui.Start(ui.New(path, cfg, log))
		// The dashboard takes everything with it when it closes, so this is
		// the only part of the run left in the scrollback.
		if summary != "" {
			fmt.Println(summary)
		}
		return err
	}
	return headless(cfg, warnings, os.Stdout)
}

// headless does one run, printing the log.
func headless(cfg *config.Config, warnings []string, out *os.File) error {
	// Colors are for people: escape codes only litter log files.
	colored := term.IsTerminal(int(out.Fd())) && os.Getenv("NO_COLOR") == ""
	log := engine.NewLogger(func(e engine.Entry) { printEntry(out, e, colored) })
	for _, warning := range warnings {
		log.Warnf("%s", warning)
	}

	// Kept listening until the end, so that a second Ctrl-C cannot kill the
	// process while it saves what it found.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)

	run := engine.Start(engine.Options{Config: cfg, Log: log, LogProgress: true})
	for {
		select {
		case s := <-signals:
			log.Infof("Received %v signal, stopping…", s)
			run.Stop()
		case <-run.Done():
			return run.Snapshot().Err
		}
	}
}

func printEntry(w io.Writer, e engine.Entry, colored bool) {
	names := [...]string{engine.Debug: "DEBUG", engine.Info: "INFO", engine.Warn: "WARN", engine.Error: "ERROR"}
	colors := [...]string{engine.Debug: "34", engine.Info: "32", engine.Warn: "33", engine.Error: "31"}
	level := fmt.Sprintf("%5s", names[e.Level])
	if colored {
		level = "\x1b[" + colors[e.Level] + "m" + level + "\x1b[0m"
	}
	// Text from sources and proxies must not control the terminal.
	text := []rune(e.Text)
	for i, r := range text {
		if r < 0x20 && r != '\t' || r >= 0x7f && r < 0xa0 {
			text[i] = ' '
		}
	}
	fmt.Fprintf(w, "%s %s %s\n", e.Time.Format("2006-01-02 15:04:05"), level, string(text))
}
