package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// An exit IP is a few bytes; anything longer is not one.
const maxExitIPBody = 64 * 1024

// A proxy's own reply headers are not trusted to be reasonably short.
const maxConnectReply = 16 * 1024

// Checker verifies proxies by fetching an https URL through them in full.
type Checker struct {
	URL            *url.URL
	Timeout        time.Duration // the whole check
	ConnectTimeout time.Duration // reaching the proxy, its handshake and TLS
	UserAgent      string
	TLS            *tls.Config // nil uses the system's trusted roots
	KeepBody       bool        // read the exit IP from the reply

	// Only SOCKS4 uses this, as it cannot name a host.
	targetIPv4 []netip.Addr
}

// NewChecker prepares a checker for an https URL.
func NewChecker(rawURL string) (*Checker, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "https" || u.Hostname() == "" {
		return nil, fmt.Errorf("check URL must be https: %q", rawURL)
	}
	return &Checker{URL: u, Timeout: 10 * time.Second, ConnectTimeout: 5 * time.Second}, nil
}

// Resolve looks up the check URL's IPv4 addresses once, for SOCKS4 proxies.
// Without any, they are asked to resolve the name themselves (SOCKS4a).
func (c *Checker) Resolve(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, c.ConnectTimeout)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", c.URL.Hostname())
	if err != nil {
		return
	}
	c.targetIPv4 = c.targetIPv4[:0]
	for _, a := range addrs {
		c.targetIPv4 = append(c.targetIPv4, a.Unmap())
	}
}

func (c *Checker) targetPort() uint16 {
	if p, err := strconv.ParseUint(c.URL.Port(), 10, 16); err == nil {
		return uint16(p)
	}
	return 443
}

// Check fetches the URL through the proxy. On success it fills in Latency,
// ExitIP and CheckedAt. Checks are never retried.
func (c *Checker) Check(ctx context.Context, p *Proxy) error {
	start := time.Now()
	deadline := start.Add(c.Timeout)
	connectDeadline := start.Add(c.ConnectTimeout)
	if deadline.Before(connectDeadline) {
		connectDeadline = deadline
	}

	connectCtx, cancel := context.WithDeadline(ctx, connectDeadline)
	defer cancel()

	dialer := net.Dialer{KeepAlive: -1}
	conn, err := dialer.DialContext(connectCtx, "tcp", p.Address())
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.Close()
	// Stopping the run interrupts checks that are waiting on the network.
	defer context.AfterFunc(ctx, func() { conn.Close() })()

	if err := conn.SetDeadline(connectDeadline); err != nil {
		return err
	}

	host := c.URL.Hostname()
	if p.Protocol == SOCKS4 && len(c.targetIPv4) > 0 {
		host = c.targetIPv4[0].String()
	}
	if err := Tunnel(conn, p, host, c.targetPort(), c.UserAgent); err != nil {
		return fmt.Errorf("%s handshake: %w", p.Protocol, err)
	}

	config := &tls.Config{}
	if c.TLS != nil {
		config = c.TLS.Clone()
	}
	config.ServerName = c.URL.Hostname()
	config.NextProtos = []string{"http/1.1"}
	config.SessionTicketsDisabled = true

	secure := tls.Client(conn, config)
	if err := secure.HandshakeContext(connectCtx); err != nil {
		return fmt.Errorf("tls: %w", err)
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}

	request := "GET " + c.URL.RequestURI() + " HTTP/1.1\r\n" +
		"Host: " + c.URL.Host + "\r\n" +
		"User-Agent: " + c.UserAgent + "\r\n" +
		"Accept: */*\r\n" +
		"Connection: close\r\n\r\n"
	if _, err := io.WriteString(secure, request); err != nil {
		return fmt.Errorf("send request: %w", err)
	}

	response, err := http.ReadResponse(bufio.NewReader(secure), &http.Request{Method: http.MethodGet})
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("HTTP status %s", response.Status)
	}

	// A proxy only works if the entire response arrives.
	var body bytes.Buffer
	if c.KeepBody {
		if _, err := io.CopyN(&body, response.Body, maxExitIPBody+1); err != nil && err != io.EOF {
			return fmt.Errorf("read body: %w", err)
		}
	}
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		return fmt.Errorf("read body: %w", err)
	}

	p.Latency = time.Since(start)
	p.CheckedAt = time.Now()
	p.ExitIP = netip.Addr{}
	if c.KeepBody && body.Len() <= maxExitIPBody {
		if ip, ok := ParseExitIP(body.Bytes()); ok {
			p.ExitIP = ip
		}
	}
	return nil
}

// Tunnel asks the proxy at the other end of conn to connect to host:port.
// The caller sets the deadline.
func Tunnel(conn net.Conn, p *Proxy, host string, port uint16, userAgent string) error {
	switch p.Protocol {
	case SOCKS4:
		return socks4(conn, p, host, port)
	case SOCKS5:
		return socks5(conn, p, host, port)
	default:
		return httpConnect(conn, p, host, port, userAgent)
	}
}

func httpConnect(conn net.Conn, p *Proxy, host string, port uint16, userAgent string) error {
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))
	var b strings.Builder
	b.WriteString("CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n")
	if userAgent != "" {
		b.WriteString("User-Agent: " + userAgent + "\r\n")
	}
	if p.HasAuth {
		token := base64.StdEncoding.EncodeToString([]byte(p.Username + ":" + p.Password))
		b.WriteString("Proxy-Authorization: Basic " + token + "\r\n")
	}
	b.WriteString("\r\n")
	if _, err := io.WriteString(conn, b.String()); err != nil {
		return err
	}

	reader := bufio.NewReader(io.LimitReader(conn, maxConnectReply))
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return err
	}
	// The body of a CONNECT reply is the tunnel itself, so it is left unread.
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("CONNECT refused: %s", response.Status)
	}
	if reader.Buffered() > 0 {
		return errors.New("proxy sent data before the tunnel was used")
	}
	return nil
}

func socks4(conn net.Conn, p *Proxy, host string, port uint16) error {
	request := binary.BigEndian.AppendUint16([]byte{4, 1}, port)
	addr, err := netip.ParseAddr(host)
	named := err != nil || !addr.Is4()
	if named {
		request = append(request, 0, 0, 0, 1) // SOCKS4a: the name follows
	} else {
		ip := addr.As4()
		request = append(request, ip[:]...)
	}
	if p.HasAuth {
		request = append(request, p.Username...)
	}
	request = append(request, 0)
	if named {
		request = append(request, host...)
		request = append(request, 0)
	}
	if _, err := conn.Write(request); err != nil {
		return err
	}

	var reply [8]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return err
	}
	if reply[0] != 0 || reply[1] != 0x5a {
		return fmt.Errorf("request rejected (code 0x%02x)", reply[1])
	}
	return nil
}

func socks5(conn net.Conn, p *Proxy, host string, port uint16) error {
	greeting := []byte{5, 1, 0}
	if p.HasAuth {
		greeting = []byte{5, 2, 0, 2}
	}
	if _, err := conn.Write(greeting); err != nil {
		return err
	}
	var choice [2]byte
	if _, err := io.ReadFull(conn, choice[:]); err != nil {
		return err
	}
	if choice[0] != 5 {
		return errors.New("not a SOCKS5 proxy")
	}

	switch {
	case choice[1] == 0:
	case choice[1] == 2 && p.HasAuth:
		if len(p.Username) > 255 || len(p.Password) > 255 {
			return errors.New("credentials too long")
		}
		login := append([]byte{1, byte(len(p.Username))}, p.Username...)
		login = append(append(login, byte(len(p.Password))), p.Password...)
		if _, err := conn.Write(login); err != nil {
			return err
		}
		var result [2]byte
		if _, err := io.ReadFull(conn, result[:]); err != nil {
			return err
		}
		if result[1] != 0 {
			return errors.New("authentication failed")
		}
	default:
		return errors.New("no acceptable authentication method")
	}

	request := []byte{5, 1, 0}
	if addr, err := netip.ParseAddr(host); err == nil && addr.Is4() {
		ip := addr.As4()
		request = append(append(request, 1), ip[:]...)
	} else if err == nil {
		ip := addr.As16()
		request = append(append(request, 4), ip[:]...)
	} else {
		if len(host) > 255 {
			return errors.New("host name too long")
		}
		// The proxy resolves the name (socks5h).
		request = append(append(request, 3, byte(len(host))), host...)
	}
	request = binary.BigEndian.AppendUint16(request, port)
	if _, err := conn.Write(request); err != nil {
		return err
	}

	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return err
	}
	if head[0] != 5 || head[1] != 0 {
		return fmt.Errorf("connect rejected (code 0x%02x)", head[1])
	}
	var rest int
	switch head[3] {
	case 1:
		rest = 4
	case 4:
		rest = 16
	case 3:
		var n [1]byte
		if _, err := io.ReadFull(conn, n[:]); err != nil {
			return err
		}
		rest = int(n[0])
	default:
		return fmt.Errorf("unknown address type %d", head[3])
	}
	_, err := io.CopyN(io.Discard, conn, int64(rest)+2)
	return err
}
