//go:build !unix

package engine

// limitWorkers has nothing to cap where there is no open-file limit.
func limitWorkers(requested int, _ *Logger) int { return requested }
