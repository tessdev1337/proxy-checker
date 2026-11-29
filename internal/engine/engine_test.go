package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cutekit-proxy/internal/config"
	"cutekit-proxy/internal/proxy"
	"cutekit-proxy/internal/testproxy"
)

func testConfig(t *testing.T) *config.Config {
	c := config.Default()
	c.Output.Path = filepath.Join(t.TempDir(), "out")
	c.Output.JSON.IncludeASN, c.Output.JSON.IncludeGeolocation = false, false
	c.Checking.Timeout = config.Seconds(5 * time.Second)
	c.Checking.ConnectTimeout = config.Seconds(2 * time.Second)
	return c
}

func file(t *testing.T, content string) config.Source {
	path := filepath.Join(t.TempDir(), "list.txt")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return config.Source{URL: path}
}

func start(t *testing.T, c *config.Config) *Run {
	url, trust := testproxy.Origin(t, nil)
	return Start(Options{Config: c, CheckURL: url, CheckTLS: trust, CacheDir: t.TempDir()})
}

func wait(t *testing.T, r *Run) Snapshot {
	select {
	case <-r.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("run did not finish")
	}
	return r.Snapshot()
}

func read(t *testing.T, path ...string) string {
	data, err := os.ReadFile(filepath.Join(path...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestWholeRun(t *testing.T) {
	web := testproxy.HTTP(t, testproxy.Options{})
	four := testproxy.SOCKS4(t, testproxy.Options{})
	five := testproxy.SOCKS5(t, testproxy.Options{Username: "me", Password: "secret"})
	dead := uint16(1)

	var attempts atomic.Int32
	sources := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		switch {
		case r.URL.Path == "/flaky" && attempts.Add(1) == 1:
			w.Header().Set("Retry-After-Ms", "1")
			w.WriteHeader(503)
		case r.URL.Path == "/flaky":
			fmt.Fprintf(w, "<td>127.0.0.1:%d</td> 127.0.0.1:%d", web, dead)
		case r.URL.Path == "/locked" && user == "u" && password == "p" && r.Header.Get("X-Key") == "k":
			// The scheme overrides the group the source is listed in.
			fmt.Fprintf(w, `["socks4://127.0.0.1:%d", "127.0.0.1:%d"]`, four, dead)
		default:
			w.WriteHeader(404)
		}
	}))
	defer sources.Close()

	c := testConfig(t)
	c.Scraping.HTTP.URLs = []config.Source{
		{URL: sources.URL + "/flaky"}, {URL: sources.URL + "/missing"},
	}
	c.Scraping.SOCKS4.URLs = []config.Source{{
		URL:       sources.URL + "/locked",
		BasicAuth: &config.BasicAuth{Username: "u", Password: "p"},
		Headers:   map[string]string{"X-Key": "k"},
	}}
	line := fmt.Sprintf("me:secret@127.0.0.1:%d", five)
	c.Scraping.SOCKS5.URLs = []config.Source{file(t, line+"\n"+line+"\n")}

	s := wait(t, start(t, c))
	if s.Err != nil {
		t.Fatal(s.Err)
	}
	if s.Total.Total != 5 || s.Total.Checked != 5 || s.Total.Working != 3 || s.Saved != 3 {
		t.Fatalf("counts %+v, saved %d", s.Total, s.Saved)
	}
	if s.Total.SourcesDone != 4 || s.Sources[1].Status != Failed || s.Sources[0].Status != Fetched {
		t.Errorf("sources %+v", s.Sources)
	}
	if attempts.Load() != 2 {
		t.Errorf("flaky source asked %d times", attempts.Load())
	}
	if !strings.HasPrefix(s.Summary, "Saved 3 of 5 proxies to ") ||
		!strings.HasSuffix(s.Summary, "(HTTP 1, SOCKS4 1, SOCKS5 1)") {
		t.Errorf("summary %q", s.Summary)
	}

	out := c.Output.Path
	if got := read(t, out, "proxies", "socks5.txt"); got != line {
		t.Errorf("socks5.txt %q", got)
	}
	all := strings.Split(read(t, out, "proxies", "all.txt"), "\n")
	if len(all) != 3 || !strings.Contains(strings.Join(all, " "), "socks5://"+line) {
		t.Errorf("all.txt %q", all)
	}
	var records []map[string]any
	if err := json.Unmarshal([]byte(read(t, out, "proxies.json")), &records); err != nil {
		t.Fatal(err)
	}
	last := 0.0
	for _, r := range records {
		if r["exit_ip"] != "203.0.113.9" || r["asn"] != nil || r["geolocation"] != nil {
			t.Errorf("record %v", r)
		}
		if timeout := r["timeout"].(float64); timeout < last {
			t.Error("not sorted by speed")
		} else {
			last = timeout
		}
	}
	if !strings.Contains(read(t, out, "proxies_pretty.json"), "\n  {\n    \"protocol\"") {
		t.Error("pretty file is not indented")
	}
	saved, err := LoadSaved(filepath.Join(out, "proxies.json"))
	if err != nil || len(saved) != 3 {
		t.Fatalf("load: %v %d", err, len(saved))
	}
	for _, name := range []string{"proxies.json.tmp", "proxies.tmp", "proxies.old"} {
		if _, err := os.Stat(filepath.Join(out, name)); err == nil {
			t.Errorf("%s left behind", name)
		}
	}

	// A second run replaces the output; one with nothing to save leaves it.
	c.Scraping.HTTP.URLs, c.Scraping.SOCKS4.URLs = nil, nil
	if s := wait(t, start(t, c)); s.Saved != 1 || s.Err != nil {
		t.Fatalf("second run %+v %v", s.Total, s.Err)
	}
	if got := read(t, out, "proxies", "http.txt"); got != "" {
		t.Errorf("stale http.txt %q", got)
	}
	c.Scraping.SOCKS5.URLs = []config.Source{file(t, "127.0.0.1:1")}
	s = wait(t, start(t, c))
	if s.Saved != 0 || !strings.HasPrefix(s.Summary, "No proxies to save") {
		t.Errorf("empty run %q", s.Summary)
	}
	if read(t, out, "proxies", "socks5.txt") != line {
		t.Error("previous results were touched")
	}
}

func TestStopSavesWhatWorks(t *testing.T) {
	good := testproxy.SOCKS5(t, testproxy.Options{})
	silent := testproxy.Listen(t, func(conn net.Conn) { io.Copy(io.Discard, conn) })

	c := testConfig(t)
	c.Checking.Timeout = config.Seconds(time.Minute)
	c.Checking.ConnectTimeout = config.Seconds(time.Minute)
	c.Scraping.SOCKS5.URLs = []config.Source{file(t,
		fmt.Sprintf("127.0.0.1:%d localhost:%d 127.0.0.1:%d", good, silent, silent))}

	r := start(t, c)
	for deadline := time.Now().Add(10 * time.Second); r.Snapshot().Total.Working < 1; {
		if time.Now().After(deadline) {
			t.Fatal("nothing worked")
		}
		time.Sleep(20 * time.Millisecond)
	}
	r.Stop()
	s := wait(t, r)
	if !s.Stopped || s.Saved != 1 || s.Total.Checked != 1 {
		t.Fatalf("%+v saved %d", s.Total, s.Saved)
	}
	if !strings.Contains(s.Summary, "found before the stop") {
		t.Errorf("summary %q", s.Summary)
	}
}

func TestSourceLimitsAndRanges(t *testing.T) {
	c := testConfig(t)
	parse := func(text string) (map[proxy.Key]struct{}, error) {
		return parseSource(c, []byte(text), proxy.HTTP)
	}
	for text, want := range map[string]int{
		"10.0.0.0/24:80": 254, "10.0.0.4/31:80": 2, "10.0.0.7/32:80": 1,
		"1.1.1.1:80 1.1.1.1:80 http://1.1.1.1:80 socks5://1.1.1.1:80": 2,
	} {
		if found, err := parse(text); err != nil || len(found) != want {
			t.Errorf("%q: %d %v", text, len(found), err)
		}
	}
	c.Scraping.MaxProxiesPerSource = 10
	if _, err := parse("10.0.0.0/16:80"); err == nil {
		t.Error("limit ignored")
	}
	c.Scraping.SOCKS5.Enabled = false
	if found, _ := parse("socks5://1.1.1.1:80 2.2.2.2:80"); len(found) != 1 {
		t.Errorf("disabled protocol kept: %v", found)
	}
}

func TestOversizedSourceIsDropped(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, strings.Repeat("x", 5000))
	}))
	defer server.Close()
	_, err := fetchSource(t.Context(), server.Client(), config.Source{URL: server.URL}, "t", 2)
	if err == nil || !strings.Contains(err.Error(), "over 2048 bytes") {
		t.Errorf("got %v", err)
	}
}

func TestScrapingThroughSocks4(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "9.9.9.9:80")
	}))
	defer server.Close()
	seen := make(chan string, 4)
	c := testConfig(t)
	c.Scraping.Proxy = fmt.Sprintf("socks4://127.0.0.1:%d", testproxy.SOCKS4(t, testproxy.Options{Seen: seen}))
	transport, err := newTransport(c)
	if err != nil {
		t.Fatal(err)
	}
	body, err := fetchSource(t.Context(), &http.Client{Transport: transport}, config.Source{URL: server.URL}, "t", 0)
	if err != nil || string(body) != "9.9.9.9:80" || len(seen) != 1 {
		t.Errorf("%q %v", body, err)
	}
}

func TestBrokenDatabaseDoesNotStopTheRun(t *testing.T) {
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "not a database")
	}))
	defer broken.Close()
	c := testConfig(t)
	c.Output.JSON.IncludeASN, c.Output.JSON.IncludeGeolocation = true, true
	c.Scraping.SOCKS5.URLs = []config.Source{file(t,
		fmt.Sprintf("127.0.0.1:%d", testproxy.SOCKS5(t, testproxy.Options{})))}
	url, trust := testproxy.Origin(t, nil)
	s := wait(t, Start(Options{
		Config: c, CheckURL: url, CheckTLS: trust, CacheDir: t.TempDir(),
		DatabaseURLs: [2]string{broken.URL, broken.URL},
	}))
	if s.Err != nil || s.Saved != 1 || s.Databases[ASNDB].OK || !s.Databases[ASNDB].Done {
		t.Errorf("%v %d %+v", s.Err, s.Saved, s.Databases)
	}
}

func TestShippedConfig(t *testing.T) {
	c, warnings, err := config.Load("../../config.toml")
	if err != nil || len(warnings) != 0 {
		t.Fatal(err, warnings)
	}
	for _, protocol := range proxy.Protocols {
		if len(c.Group(protocol).URLs) == 0 {
			t.Errorf("no %s sources", protocol)
		}
	}
}

func TestConfigForms(t *testing.T) {
	c, warnings, err := config.Parse(`
nonsense = 1
[checking]
timeout = 3
[scraping.http]
enabled = true
urls = ["a.txt", { url = "b", basic_auth = { username = "u" }, headers = { A = "b" } }]`)
	if err != nil || len(warnings) != 1 {
		t.Fatal(err, warnings)
	}
	urls := c.Scraping.HTTP.URLs
	if len(urls) != 2 || urls[1].BasicAuth.Username != "u" || urls[1].Headers["A"] != "b" ||
		c.Checking.Timeout.Duration() != 3*time.Second {
		t.Errorf("%+v", c)
	}
	for _, bad := range []string{
		"[checking]\ntimeout = 0", "[checking]\nmax_concurrent_checks = 0",
		"[output.txt]\nenabled=false\n[output.json]\nenabled=false",
		"[scraping]\nproxy = \"ftp://x\"",
		"[scraping.http]\nurls = [{ url = \"a\", header = {} }]",
	} {
		if _, _, err := config.Parse(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
