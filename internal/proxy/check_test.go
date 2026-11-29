package proxy_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"cutekit-proxy/internal/proxy"
	"cutekit-proxy/internal/testproxy"
)

func newChecker(t *testing.T, handler http.HandlerFunc) *proxy.Checker {
	url, trust := testproxy.Origin(t, handler)
	c, err := proxy.NewChecker(url)
	if err != nil {
		t.Fatal(err)
	}
	c.TLS, c.KeepBody, c.UserAgent = trust, true, "test"
	return c
}

func local(protocol proxy.Protocol, port uint16) *proxy.Proxy {
	return &proxy.Proxy{Key: proxy.Key{Protocol: protocol, Host: "127.0.0.1", Port: port}}
}

func TestCheckThroughEveryProtocol(t *testing.T) {
	c := newChecker(t, nil)
	servers := map[proxy.Protocol]func(testing.TB, testproxy.Options) uint16{
		proxy.HTTP: testproxy.HTTP, proxy.SOCKS4: testproxy.SOCKS4, proxy.SOCKS5: testproxy.SOCKS5,
	}
	for protocol, serve := range servers {
		open := local(protocol, serve(t, testproxy.Options{}))
		if err := c.Check(context.Background(), open); err != nil {
			t.Fatalf("%s: %v", protocol, err)
		}
		if open.Latency <= 0 || open.ExitIP != netip.MustParseAddr("203.0.113.9") {
			t.Errorf("%s: latency %v, exit %v", protocol, open.Latency, open.ExitIP)
		}

		locked := local(protocol, serve(t, testproxy.Options{Username: "user", Password: "pass"}))
		if err := c.Check(context.Background(), locked); err == nil {
			t.Errorf("%s: passed without credentials", protocol)
		}
		locked.Username, locked.Password, locked.HasAuth = "user", "pass", true
		if err := c.Check(context.Background(), locked); err != nil {
			t.Errorf("%s with credentials: %v", protocol, err)
		}
	}
}

func TestProtocolsAreNotInterchangeable(t *testing.T) {
	c := newChecker(t, nil)
	c.Timeout, c.ConnectTimeout = 2*time.Second, time.Second
	port := testproxy.HTTP(t, testproxy.Options{})
	for _, protocol := range []proxy.Protocol{proxy.SOCKS4, proxy.SOCKS5} {
		if c.Check(context.Background(), local(protocol, port)) == nil {
			t.Errorf("an http proxy passed as %s", protocol)
		}
	}
}

func TestSocks4UsesResolvedAddressElseTheName(t *testing.T) {
	url, trust := testproxy.Origin(t, nil)
	// The test certificate also names example.com.
	named := strings.Replace(url, "127.0.0.1", "localhost", 1)
	c, err := proxy.NewChecker(named)
	if err != nil {
		t.Fatal(err)
	}
	trust.ServerName = "example.com"
	c.TLS = trust

	seen := make(chan string, 1)
	p := local(proxy.SOCKS4, testproxy.SOCKS4(t, testproxy.Options{Seen: seen}))
	c.Check(context.Background(), p) // SOCKS4a: unresolved
	if target := <-seen; !strings.HasPrefix(target, "localhost:") {
		t.Errorf("expected the name, got %s", target)
	}
	c.Resolve(context.Background())
	c.Check(context.Background(), p)
	if target := <-seen; !strings.HasPrefix(target, "127.0.0.1:") {
		t.Errorf("expected the address, got %s", target)
	}
}

func TestBadResponsesFail(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"status": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) },
		"truncated": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "1.2.3.4")
		},
		"stalls": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "1.2.3.4")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		},
	} {
		c := newChecker(t, handler)
		c.Timeout, c.ConnectTimeout = time.Second, time.Second
		if err := c.Check(context.Background(), local(proxy.HTTP, testproxy.HTTP(t, testproxy.Options{}))); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
}

func TestUntrustedCertificateFails(t *testing.T) {
	c := newChecker(t, nil)
	c.TLS = nil
	err := c.Check(context.Background(), local(proxy.HTTP, testproxy.HTTP(t, testproxy.Options{})))
	if err == nil || !strings.Contains(err.Error(), "tls") {
		t.Errorf("got %v", err)
	}
}

func TestLongBodyStillWorksWithoutExitIP(t *testing.T) {
	c := newChecker(t, func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, strings.Repeat("1", 200_000))
	})
	p := local(proxy.SOCKS5, testproxy.SOCKS5(t, testproxy.Options{}))
	if err := c.Check(context.Background(), p); err != nil || p.ExitIP.IsValid() {
		t.Errorf("err %v, exit %v", err, p.ExitIP)
	}
}

func TestTimeoutsAndStop(t *testing.T) {
	c := newChecker(t, nil)
	silent := testproxy.Listen(t, func(conn net.Conn) { io.Copy(io.Discard, conn) })
	c.Timeout, c.ConnectTimeout = 10*time.Second, 300*time.Millisecond
	start := time.Now()
	if c.Check(context.Background(), local(proxy.SOCKS5, silent)) == nil || time.Since(start) > 3*time.Second {
		t.Errorf("connect timeout not applied: %v", time.Since(start))
	}

	c.ConnectTimeout = 10 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	start = time.Now()
	if c.Check(ctx, local(proxy.HTTP, silent)) == nil || time.Since(start) > 3*time.Second {
		t.Errorf("stop not applied: %v", time.Since(start))
	}
}
