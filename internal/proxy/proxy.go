// Package proxy defines proxies, finds them in text and checks that they work.
package proxy

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// Protocol is the way a proxy is spoken to.
type Protocol uint8

// The supported protocols, in the order they are sorted and shown.
const (
	HTTP Protocol = iota
	SOCKS4
	SOCKS5
)

// Protocols lists every protocol.
var Protocols = [...]Protocol{HTTP, SOCKS4, SOCKS5}

// String returns the lowercase name, as used in schemes and file names.
func (p Protocol) String() string {
	switch p {
	case SOCKS4:
		return "socks4"
	case SOCKS5:
		return "socks5"
	default:
		return "http"
	}
}

// MarshalText makes JSON show the name instead of the number.
func (p Protocol) MarshalText() ([]byte, error) { return []byte(p.String()), nil }

// ParseProtocol understands the schemes found in proxy lists.
func ParseProtocol(s string) (Protocol, bool) {
	switch strings.ToLower(s) {
	case "http", "https":
		return HTTP, true
	case "socks4", "socks4a":
		return SOCKS4, true
	case "socks5", "socks5h":
		return SOCKS5, true
	}
	return 0, false
}

// Key identifies a proxy; two proxies with equal keys are the same one.
type Key struct {
	Protocol Protocol
	Host     string
	Port     uint16
	Username string
	Password string
	HasAuth  bool
}

// Proxy is one proxy and, once checked, what the check found out about it.
type Proxy struct {
	Key

	// Latency is how long the whole check request took. Zero means unchecked.
	Latency time.Duration
	// ExitIP is the address the check site saw. Invalid when unknown.
	ExitIP netip.Addr
	// ASN and Geo are the database records of the exit IP, nil when unknown.
	ASN map[string]any
	Geo map[string]any
	// CheckedAt is when the check succeeded.
	CheckedAt time.Time
}

// Address returns host:port.
func (p *Proxy) Address() string {
	return net.JoinHostPort(p.Host, strconv.Itoa(int(p.Port)))
}

// Text returns [protocol://][user:password@]host:port.
func (p *Proxy) Text(includeProtocol bool) string {
	var b strings.Builder
	if includeProtocol {
		b.WriteString(p.Protocol.String())
		b.WriteString("://")
	}
	if p.HasAuth {
		b.WriteString(p.Username)
		b.WriteByte(':')
		b.WriteString(p.Password)
		b.WriteByte('@')
	}
	b.WriteString(p.Host)
	b.WriteByte(':')
	b.WriteString(strconv.Itoa(int(p.Port)))
	return b.String()
}
