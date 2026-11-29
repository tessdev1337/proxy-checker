package engine

import (
	"fmt"
	"strconv"
)

// Grouped writes a number with thousands separators.
func Grouped(n int) string {
	digits := strconv.Itoa(n)
	out := make([]byte, 0, len(digits)+len(digits)/3)
	for i := range len(digits) {
		if i > 0 && (len(digits)-i)%3 == 0 && digits[i-1] != '-' {
			out = append(out, ',')
		}
		out = append(out, digits[i])
	}
	return string(out)
}

// Plural picks the right noun.
func Plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// Clock writes seconds as m:ss, or h:mm:ss from an hour up.
func Clock(seconds int) string {
	if hours := seconds / 3600; hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, seconds/60%60, seconds%60)
	}
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}
