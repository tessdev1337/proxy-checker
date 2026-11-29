package ui

import (
	"encoding/csv"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"cutekit-proxy/internal/config"
	"cutekit-proxy/internal/engine"
	"cutekit-proxy/internal/testproxy"
)

type harness struct {
	t      *testing.T
	app    *App
	screen tcell.SimulationScreen
}

// newHarness builds a dashboard whose runs only use servers on 127.0.0.1.
func newHarness(t *testing.T, proxies string, width, height int) *harness {
	dir := t.TempDir()
	list := filepath.Join(dir, "list.txt")
	if err := os.WriteFile(list, []byte(proxies), 0o644); err != nil {
		t.Fatal(err)
	}
	var sources []string
	for i := range 14 {
		name := filepath.Join(dir, fmt.Sprintf("empty%02d.txt", i))
		os.WriteFile(name, nil, 0o644)
		sources = append(sources, fmt.Sprintf("%q", filepath.ToSlash(name)))
	}
	text := fmt.Sprintf(`
[output]
path = %q
[output.json]
enabled = true
include_asn = false
include_geolocation = false
[checking]
max_concurrent_checks = 16
timeout = 30
connect_timeout = 30
[scraping.socks5]
urls = [%q, %s]
`, filepath.ToSlash(filepath.Join(dir, "out")), filepath.ToSlash(list), strings.Join(sources, ", "))
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}

	app := New(path, cfg, engine.NewLogger(nil))
	app.exportTo = dir
	url, trust := testproxy.Origin(t, nil)
	app.startRun = func(o engine.Options) *engine.Run {
		o.CheckURL, o.CheckTLS, o.CacheDir = url, trust, dir
		return engine.Start(o)
	}

	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(screen.Fini)
	screen.SetSize(width, height)
	h := &harness{t, app, screen}
	h.draw()
	return h
}

func (h *harness) draw() { h.app.Tick(); h.app.Draw(h.screen) }

// pageText is the whole page, including what is scrolled out of view.
func (h *harness) pageText() string {
	var b strings.Builder
	for _, row := range h.app.page(h.app.width).rows {
		for _, c := range row {
			b.WriteString(c.text)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func (h *harness) screenText() string {
	cells, _, _ := h.screen.GetContents()
	var b strings.Builder
	for _, c := range cells {
		b.WriteString(string(c.Runes))
	}
	return b.String()
}

func (h *harness) expect(text ...string) {
	h.t.Helper()
	page := h.pageText()
	for _, want := range text {
		if !strings.Contains(page, want) {
			h.t.Fatalf("page lacks %q:\n%s", want, page)
		}
	}
}

func (h *harness) press(key tcell.Key, r rune) {
	h.app.Handle(tcell.NewEventKey(key, r, tcell.ModNone))
	h.draw()
}

func (h *harness) typeText(s string) {
	for _, r := range s {
		h.press(tcell.KeyRune, r)
	}
}

func (h *harness) click(id control) {
	h.t.Helper()
	r, ok := h.app.controls[id]
	if !ok {
		h.t.Fatalf("control %d is not on the page", id)
	}
	h.app.scroll = max(0, r.y-2)
	h.draw()
	x, y := r.x+r.w/2, r.y+r.h/2-h.app.scroll
	h.app.Handle(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
	h.app.Handle(tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
	h.draw()
}

func (h *harness) waitFor(condition func(engine.Snapshot) bool) {
	h.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !condition(h.app.Run().Snapshot()) {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out: %+v", h.app.Run().Snapshot())
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.draw()
}

func TestRunSearchAndExport(t *testing.T) {
	var list strings.Builder
	for range 9 {
		fmt.Fprintf(&list, "127.0.0.1:%d ", testproxy.SOCKS5(t, testproxy.Options{}))
	}
	list.WriteString("127.0.0.1:1")
	h := newHarness(t, list.String(), 150, 50)
	h.expect("https://httpbin.org/ip", "start ✿", "idle", "nothing checked yet", "awaiting query")
	if h.app.cursorY != -1 {
		t.Error("cursor shown without a focused input")
	}

	h.click(ctlToggle)
	h.waitFor(func(s engine.Snapshot) bool { return s.Done })
	h.expect("done", "90.0% hit rate", "10 / 10", "15 / 15 sources", "Started checking 10 proxies",
		"Saved 9 of 10 proxies", "start ✿")
	if !strings.Contains(h.screenText(), "saved 9 proxies") {
		t.Error("no toast after the run")
	}
	if len(h.app.saved) != 9 {
		t.Errorf("saved results not reloaded: %d", len(h.app.saved))
	}

	h.press(tcell.KeyF3, 0)
	h.typeText("127.0.0.1")
	h.press(tcell.KeyEnter, 0)
	h.expect("9 results", "export csv", "203.0.113.9")
	h.click(ctlLimit)
	h.press(tcell.KeyCtrlU, 0)
	h.typeText("4x")
	h.press(tcell.KeyEnter, 0)
	h.expect("4 results · limited")

	h.click(ctlExport)
	files, _ := filepath.Glob(filepath.Join(h.app.exportTo, "cutekit_export_*.csv"))
	if len(files) != 1 {
		t.Fatalf("exports: %v", files)
	}
	file, _ := os.Open(files[0])
	defer file.Close()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil || len(rows) != 5 || rows[1][0] != "socks5" || rows[1][6] != "203.0.113.9" {
		t.Fatalf("csv %v %v", rows, err)
	}

	h.click(ctlProtocol) // all -> http
	h.click(ctlSearch)
	h.expect("nothing found")
	if strings.Contains(h.pageText(), "export csv") {
		t.Error("export offered without results")
	}

	// Source list scrolls with the wheel; at its end the page scrolls instead.
	r := h.app.controls[ctlSources]
	h.app.scroll = r.y - 2
	h.draw()
	wheel := func() {
		h.app.Handle(tcell.NewEventMouse(r.x+5, r.y+6-h.app.scroll, tcell.WheelDown, tcell.ModNone))
		h.draw()
	}
	before := h.app.scroll
	wheel()
	if h.app.sourceScroll != 3 || h.app.scroll != before {
		t.Errorf("sources %d, page %d", h.app.sourceScroll, h.app.scroll)
	}
	wheel()
	wheel()
	if h.app.sourceScroll != 5 || h.app.scroll == before {
		t.Errorf("sources %d, page %d (was %d)", h.app.sourceScroll, h.app.scroll, before)
	}

	h.press(tcell.KeyF6, 0)
	h.expect("idle", "from the last save")

	h.press(tcell.KeyRune, 'q')
	if h.app.Done() {
		return
	}
	// q typed into the focused input is text, so leave it first.
	h.press(tcell.KeyEscape, 0)
	h.press(tcell.KeyRune, 'q')
	if !h.app.Done() {
		t.Error("q did not quit")
	}
}

func TestStopThenQuit(t *testing.T) {
	good := testproxy.SOCKS5(t, testproxy.Options{})
	silent := testproxy.Listen(t, func(conn net.Conn) { io.Copy(io.Discard, conn) })
	h := newHarness(t, fmt.Sprintf("127.0.0.1:%d 127.0.0.1:%d", good, silent), 100, 30)

	h.press(tcell.KeyF5, 0)
	h.waitFor(func(s engine.Snapshot) bool { return s.Total.Working == 1 })
	h.expect("checking", "stop ✕")
	h.press(tcell.KeyF6, 0)
	if h.app.Run() == nil {
		t.Fatal("reload dropped a running scan")
	}
	h.press(tcell.KeyRune, 'q')
	if h.app.Done() {
		t.Fatal("the first q must only stop")
	}
	h.waitFor(func(s engine.Snapshot) bool { return s.Done })
	h.expect("stopped", "found before the stop")
	h.press(tcell.KeyRune, 'q')
	if !h.app.Done() {
		t.Error("the second q must quit")
	}
}

func TestBadInput(t *testing.T) {
	h := newHarness(t, "127.0.0.1:1", 130, 40)
	h.click(ctlThreads)
	h.press(tcell.KeyCtrlU, 0)
	h.typeText("0")
	h.press(tcell.KeyEnter, 0)
	if h.app.Run() != nil || !strings.Contains(h.screenText(), "threads must be") {
		t.Error("zero threads accepted")
	}
	os.WriteFile(h.app.configPath, []byte("[checking]\ntimeout = -1"), 0o644)
	h.press(tcell.KeyF5, 0)
	if h.app.Run() != nil {
		t.Error("broken config accepted")
	}
}

func TestEverySizeDraws(t *testing.T) {
	h := newHarness(t, "127.0.0.1:1", 80, 24)
	for _, size := range [][2]int{{1, 1}, {10, 3}, {40, 10}, {80, 24}, {119, 30}, {120, 30}, {250, 70}} {
		h.screen.SetSize(size[0], size[1])
		h.draw()
		for range 30 {
			h.press(tcell.KeyTab, 0)
		}
		h.press(tcell.KeyPgDn, 0)
		h.press(tcell.KeyUp, 0)
	}
	// The pixel logo and the status must fit side by side from 120 columns.
	h.screen.SetSize(120, 30)
	h.draw()
	h.expect(pixelLines("cutekit proxy")[0], "● idle")
	// Terminals with few colors get frames where the others get fills.
	h.app.flat = true
	h.draw()
	h.expect("╭", "● idle")
}

func TestHostileTextIsHarmless(t *testing.T) {
	c := newCanvas(20)
	c.text(0, 0, "a\x1b[31m\x07b\r\nc", fg(colText), 20)
	var got strings.Builder
	for _, cell := range c.rows[0] {
		got.WriteString(cell.text)
	}
	if strings.ContainsAny(got.String(), "\x1b\x07\r\n") {
		t.Errorf("%q", got.String())
	}
	if spreadsheetSafe("=1+1") != "'=1+1" || spreadsheetSafe("1.2.3.4") != "1.2.3.4" {
		t.Error("formula not neutralised")
	}
}
