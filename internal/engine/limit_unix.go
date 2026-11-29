//go:build unix

package engine

import "syscall"

// Left for what isn't a check: the terminal, DNS, the output.
const reservedDescriptors = 16

// limitWorkers caps the number of checks by the open-file limit, raising it first.
func limitWorkers(requested int, log *Logger) int {
	var limit syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit) != nil {
		return requested
	}
	raised := limit
	raised.Cur = raised.Max
	if syscall.Setrlimit(syscall.RLIMIT_NOFILE, &raised) == nil {
		limit = raised
	}
	available := max(1, int(min(uint64(limit.Cur), 1<<30))-reservedDescriptors)
	if requested > available {
		log.Warnf("max_concurrent_checks is too high for your OS; using %d", available)
		return available
	}
	return requested
}
