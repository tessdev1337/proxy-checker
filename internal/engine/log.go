package engine

import (
	"fmt"
	"sync"
	"time"
)

// Level is how serious a log entry is.
type Level int

// Log levels.
const (
	Debug Level = iota
	Info
	Warn
	Error
)

const logCapacity = 2000

// Entry is one log line.
type Entry struct {
	Time  time.Time
	Level Level
	Text  string
}

// Logger keeps the latest entries and optionally forwards each one.
type Logger struct {
	mu      sync.Mutex
	entries []Entry
	debug   bool
	sink    func(Entry)
}

// NewLogger creates a logger. sink may be nil.
func NewLogger(sink func(Entry)) *Logger { return &Logger{sink: sink} }

// SetDebug turns debug entries on or off.
func (l *Logger) SetDebug(on bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.debug = on
}

// DebugEnabled reports whether debug entries are kept.
func (l *Logger) DebugEnabled() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.debug
}

func (l *Logger) add(level Level, format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if level == Debug && !l.debug {
		return
	}
	entry := Entry{Time: time.Now(), Level: level, Text: fmt.Sprintf(format, args...)}
	l.entries = append(l.entries, entry)
	if len(l.entries) > 2*logCapacity {
		l.entries = append(l.entries[:0], l.entries[len(l.entries)-logCapacity:]...)
	}
	if l.sink != nil {
		l.sink(entry)
	}
}

// Debugf logs when debugging is on.
func (l *Logger) Debugf(format string, args ...any) { l.add(Debug, format, args...) }

// Infof logs normal progress.
func (l *Logger) Infof(format string, args ...any) { l.add(Info, format, args...) }

// Warnf logs something that went wrong without stopping the run.
func (l *Logger) Warnf(format string, args ...any) { l.add(Warn, format, args...) }

// Errorf logs a failure.
func (l *Logger) Errorf(format string, args ...any) { l.add(Error, format, args...) }

// Entries returns a copy of the kept entries, oldest first.
func (l *Logger) Entries() []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	first := max(0, len(l.entries)-logCapacity)
	return append([]Entry(nil), l.entries[first:]...)
}
