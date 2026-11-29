package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"cutekit-proxy/internal/config"
	"cutekit-proxy/internal/proxy"
)

// Far more than a real list needs. It has to hold while reading: a compressed
// reply can unpack to more than fits in memory.
const maxBytesPerProxy = 1024

const (
	maxRetries     = 2
	initialBackoff = 500 * time.Millisecond
	maxBackoff     = 8 * time.Second
)

// newTransport builds the connection settings for sources and databases.
func newTransport(c *config.Config) (*http.Transport, error) {
	connect := c.Scraping.ConnectTimeout.Duration()
	dialer := &net.Dialer{Timeout: connect}
	t := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         dialer.DialContext,
		TLSHandshakeTimeout: connect,
		ForceAttemptHTTP2:   true,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     30 * time.Second,
	}

	raw := strings.TrimSpace(c.Scraping.Proxy)
	if raw == "" {
		return t, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	switch u.Scheme {
	case "socks4", "socks4a":
		// net/http has no SOCKS4 support, so the tunnel is made while dialing.
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil {
			port = 1080
		}
		via := &proxy.Proxy{Key: proxy.Key{
			Protocol: proxy.SOCKS4,
			Host:     u.Hostname(),
			Port:     uint16(port),
			Username: u.User.Username(),
			HasAuth:  u.User != nil,
		}}
		t.Proxy = nil
		t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, portText, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			target, err := strconv.ParseUint(portText, 10, 16)
			if err != nil {
				return nil, err
			}
			conn, err := dialer.DialContext(ctx, network, via.Address())
			if err != nil {
				return nil, err
			}
			conn.SetDeadline(time.Now().Add(connect))
			if err := proxy.Tunnel(conn, via, host, uint16(target), ""); err != nil {
				conn.Close()
				return nil, &net.OpError{Op: "proxyconnect", Net: network, Err: err}
			}
			conn.SetDeadline(time.Time{})
			return conn, nil
		}
	default:
		t.Proxy = http.ProxyURL(u)
	}
	return t, nil
}

func retryStatus(status int) bool {
	switch status {
	case 408, 429, 500, 502, 503, 504:
		return true
	}
	return false
}

func backoff(attempt int) time.Duration {
	d := time.Duration(float64(initialBackoff) * math.Pow(2, float64(attempt)))
	return min(d, maxBackoff)
}

func retryAfter(h http.Header) (time.Duration, bool) {
	if ms, err := strconv.ParseUint(h.Get("Retry-After-Ms"), 10, 32); err == nil {
		return time.Duration(ms) * time.Millisecond, true
	}
	value := h.Get("Retry-After")
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second, true
	}
	if date, err := http.ParseTime(value); err == nil {
		if d := time.Until(date); d >= 0 {
			return d, true
		}
	}
	return 0, false
}

// retryDelay says how long to wait before the next attempt. It refuses when the
// server asks for a longer wait than all the retries would take anyway.
func retryDelay(h http.Header, attempt int) (time.Duration, bool) {
	if h != nil {
		if after, ok := retryAfter(h); ok {
			var total time.Duration
			for i := range maxRetries {
				total += backoff(i)
			}
			return after, after <= total
		}
	}
	jitter := 1 - 0.25*rand.Float64()
	return time.Duration(float64(backoff(attempt)) * jitter), true
}

func connectError(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) && (op.Op == "dial" || op.Op == "proxyconnect") {
		return true
	}
	return strings.Contains(err.Error(), "TLS handshake timeout")
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// get sends a GET request, retrying temporary failures. A 4xx or 5xx answer is
// an error. The caller closes the body.
func get(ctx context.Context, client *http.Client, request *http.Request) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		response, err := client.Do(request.Clone(ctx))
		var delay time.Duration
		retry := false
		switch {
		case err != nil:
			if attempt < maxRetries && ctx.Err() == nil && connectError(err) {
				delay, retry = retryDelay(nil, attempt)
			}
		case response.StatusCode >= 400:
			if attempt < maxRetries && retryStatus(response.StatusCode) {
				delay, retry = retryDelay(response.Header, attempt)
			}
			response.Body.Close()
			err = fmt.Errorf("HTTP status %s for url (%s)", response.Status, request.URL.Redacted())
		default:
			return response, nil
		}
		if !retry {
			return nil, err
		}
		if err := sleep(ctx, delay); err != nil {
			return nil, err
		}
	}
}

// localPath returns the file a source refers to, if it is not a web address.
func localPath(source string) (string, bool) {
	lower := strings.ToLower(source)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return "", false
	}
	if strings.HasPrefix(lower, "file://") {
		if u, err := url.Parse(source); err == nil {
			path := u.Path
			// file:///C:/list.txt parses with a slash before the drive letter.
			if runtime.GOOS == "windows" && len(path) > 2 && path[0] == '/' && path[2] == ':' {
				path = path[1:]
			}
			if u.Host != "" && u.Host != "localhost" {
				path = `//` + u.Host + path
			}
			return filepath.FromSlash(path), true
		}
	}
	return source, true
}

func fetchSource(ctx context.Context, client *http.Client, source config.Source, userAgent string, maxProxies int) ([]byte, error) {
	if path, ok := localPath(source.URL); ok {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("failed to read file: %w", err)
		}
		return data, nil
	}

	request, err := http.NewRequest(http.MethodGet, source.URL, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", userAgent)
	if source.BasicAuth != nil {
		request.SetBasicAuth(source.BasicAuth.Username, source.BasicAuth.Password)
	}
	for name, value := range source.Headers {
		request.Header.Set(name, value)
	}

	response, err := get(ctx, client, request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	limit := int64(math.MaxInt64 - 1)
	if maxProxies > 0 && int64(maxProxies) < limit/maxBytesPerProxy {
		limit = int64(maxProxies) * maxBytesPerProxy
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("response is over %d bytes - skipped", limit)
	}
	return body, nil
}

var errTooMany = errors.New("too many proxies")

// parseSource finds the proxies in a source's text. fallback is the protocol of
// entries without a scheme.
func parseSource(c *config.Config, text []byte, fallback proxy.Protocol) (map[proxy.Key]struct{}, error) {
	found := make(map[proxy.Key]struct{})
	limit := c.Scraping.MaxProxiesPerSource
	var failure error

	proxy.Matches(text, func(m proxy.Match) bool {
		protocol := fallback
		if m.Scheme != "" {
			parsed, ok := proxy.ParseProtocol(m.Scheme)
			if !ok {
				return true
			}
			protocol = parsed
		}
		if !c.Enabled(protocol) {
			return true
		}
		key := proxy.Key{
			Protocol: protocol,
			Host:     m.Host,
			Port:     m.Port,
			Username: m.Username,
			Password: m.Password,
			HasAuth:  m.HasAuth,
		}
		full := func() bool { return limit > 0 && len(found) > limit }

		if prefix, err := netip.ParsePrefix(m.HostCIDR); err == nil && prefix.Addr().Is4() {
			forEachHost(prefix, func(addr netip.Addr) bool {
				key.Host = addr.String()
				found[key] = struct{}{}
				return !full()
			})
		} else {
			found[key] = struct{}{}
		}
		// Checked after inserting, so duplicates and CIDR ranges count as the
		// unique proxies they add.
		if full() {
			failure = errTooMany
			return false
		}
		return true
	})

	return found, failure
}

// forEachHost walks the usable addresses of an IPv4 range: all but the network
// and broadcast addresses, which /31 and /32 do not have.
func forEachHost(prefix netip.Prefix, yield func(netip.Addr) bool) {
	prefix = prefix.Masked()
	count := uint64(1) << (32 - prefix.Bits())
	addr := prefix.Addr()
	for i := uint64(0); i < count; i, addr = i+1, addr.Next() {
		if prefix.Bits() < 31 && (i == 0 || i == count-1) {
			continue
		}
		if !yield(addr) {
			return
		}
	}
}
