package proxy

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// Match is one proxy found in a piece of text.
type Match struct {
	Scheme   string // empty when the text had none
	Username string
	Password string
	HasAuth  bool
	HostCIDR string // host with its /prefix, if it had one
	Host     string
	Port     uint16
}

const (
	octet = `(?:[0-9]|[1-9][0-9]|1[0-9]{2}|2[0-4][0-9]|25[0-5])`
	label = `[0-9A-Za-z](?:[\-0-9A-Za-z]{0,61}[0-9A-Za-z])?`
	// A top-level label, and a bare host name, must not be mistaken for numbers.
	tld    = `[A-Za-z](?:[\-0-9A-Za-z]{0,61}[0-9A-Za-z])?`
	bare   = `[A-Za-z](?:[\-A-Za-z]{0,61}[A-Za-z])?`
	scheme = `(?:(?:[Hh][Tt][Tt][Pp][Ss]?|[Ss][Oo][Cc][Kk][Ss]4[Aa]?|[Ss][Oo][Cc][Kk][Ss]5[Hh]?)://)?`
	auth   = `(?:[0-9A-Za-z]{1,64}:[0-9A-Za-z]{1,64}@)?`
	host   = `(?:(?:` + label + `\.){1,15}` + tld + `|` + bare + `|` + octet + `(?:\.` + octet + `){3})`
	cidr   = `(?:/(?:1[6-9]|2[0-9]|3[0-2]))?`
	port   = `(?:[0-9]|[1-9][0-9]{1,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5])`
)

var pattern = regexp.MustCompile(
	`(?:^|[^0-9A-Za-z])` + scheme + auth + host + cidr + `:` + port + `(?:[^0-9A-Za-z]|$)`)

func alphanumeric(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// A proxy is written with these characters only, so text can be cut into runs
// of them and the (slow) pattern tried just on the runs that could hold one.
func proxyChar(c byte) bool {
	return alphanumeric(c) || c == '.' || c == '-' || c == '/' || c == ':' || c == '@'
}

// hasPort reports whether the run contains a colon followed by a digit.
func hasPort(run []byte) bool {
	for {
		i := bytes.IndexByte(run, ':')
		if i < 0 || i+1 >= len(run) {
			return false
		}
		if run[i+1] >= '0' && run[i+1] <= '9' {
			return true
		}
		run = run[i+1:]
	}
}

// Matches calls yield for every proxy in the text, until yield returns false.
// Any format works as long as host and port stay together.
func Matches(text []byte, yield func(Match) bool) {
	for i := 0; i < len(text); {
		if !proxyChar(text[i]) {
			i++
			continue
		}
		end := i + 1
		for end < len(text) && proxyChar(text[end]) {
			end++
		}
		if run := text[i:end]; hasPort(run) && !matchRun(run, yield) {
			return
		}
		i = end
	}
}

func matchRun(run []byte, yield func(Match) bool) bool {
	for start := 0; start < len(run); {
		loc := pattern.FindIndex(run[start:])
		if loc == nil {
			break
		}
		span := run[start+loc[0] : start+loc[1]]
		end := start + loc[1]

		first, last := 0, len(span)
		for first < last && !alphanumeric(span[first]) {
			first++
		}
		for last > first && !alphanumeric(span[last-1]) {
			last--
		}

		// The separator after one proxy may also be the one before the next.
		start = end - (len(span) - last)

		if m, ok := split(string(span[first:last])); ok {
			if !yield(m) {
				return false
			}
		} else {
			start = end
		}
	}
	return true
}

func split(core string) (Match, bool) {
	var m Match
	rest := core
	if i := strings.Index(rest, "://"); i >= 0 {
		m.Scheme, rest = rest[:i], rest[i+3:]
	}
	if at := strings.IndexByte(rest, '@'); at >= 0 {
		user, password, found := strings.Cut(rest[:at], ":")
		if !found {
			return m, false
		}
		m.Username, m.Password, m.HasAuth = user, password, true
		rest = rest[at+1:]
	}
	colon := strings.LastIndexByte(rest, ':')
	if colon < 0 {
		return m, false
	}
	number, err := strconv.ParseUint(rest[colon+1:], 10, 16)
	if err != nil {
		return m, false
	}
	m.Port = uint16(number)
	m.HostCIDR = rest[:colon]
	m.Host, _, _ = strings.Cut(m.HostCIDR, "/")
	return m, true
}

func parseIPv4(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, ':'); i >= 0 {
		if _, err := strconv.ParseUint(s[i+1:], 10, 16); err == nil {
			s = s[:i]
		}
	}
	addr, err := netip.ParseAddr(s)
	if err != nil || !addr.Is4() {
		return netip.Addr{}, false
	}
	return addr, true
}

// ParseExitIP reads the address from a check response: either the bare address
// or httpbin-style {"origin": "..."}.
func ParseExitIP(body []byte) (netip.Addr, bool) {
	body = bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF}) // byte order mark
	var reply struct {
		Origin *string `json:"origin"`
	}
	if json.Unmarshal(body, &reply) == nil && reply.Origin != nil {
		// A proxy that reveals its client turns this into "client, exit".
		parts := strings.Split(*reply.Origin, ",")
		return parseIPv4(parts[len(parts)-1])
	}
	return parseIPv4(string(body))
}
