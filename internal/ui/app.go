// Package ui is the cutekit proxy terminal dashboard.
package ui

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"cutekit-proxy/internal/config"
	"cutekit-proxy/internal/engine"
	"cutekit-proxy/internal/proxy"
)

const (
	toastTime  = 3 * time.Second
	maxThreads = 100_000
	maxLimit   = 1000
)

type hit struct {
	r      rect
	id     control
	action func()
}

// scrollArea is a part of the page the wheel scrolls on its own.
type scrollArea struct {
	r        rect
	offset   *int
	last     int  // the largest offset there is anything to show at
	reversed bool // the logs count from the newest line at the bottom
}

type toast struct {
	text  string
	bad   bool
	until time.Time
}

// App is the dashboard's state.
type App struct {
	configPath string
	cfg        *config.Config
	log        *engine.Logger

	run        *engine.Run
	runEnabled [3]bool
	announced  bool

	// The output of an earlier run, shown until a new one starts.
	saved                            []*proxy.Proxy
	savedFastest                     []*proxy.Proxy
	savedAverage, savedMin, savedMax time.Duration

	threads, query, limit textInput
	protocol              int // 0 is all, then proxy.Protocols
	results               []*proxy.Proxy
	limited, searched     bool
	lastQuery             string

	focus                                         control
	scroll, sourceScroll, logScroll, resultScroll int
	pageHeight, width, height                     int
	reveal                                        bool // scroll the focused control into view
	flat                                          bool // too few terminal colors for gradients
	pressed                                       bool
	toasts                                        []toast
	hits                                          []hit
	areas                                         []scrollArea
	controls                                      map[control]rect
	cursorX, cursorY                              int
	quit                                          bool

	// Replaced by tests.
	checkURL string
	startRun func(engine.Options) *engine.Run
	exportTo string // directory for CSV exports
}

// New creates the dashboard for an already loaded config.
func New(configPath string, cfg *config.Config, log *engine.Logger) *App {
	a := &App{
		configPath: configPath,
		cfg:        cfg,
		log:        log,
		threads:    newInput(strconv.Itoa(cfg.Checking.MaxConcurrentChecks), true, 6, ""),
		query:      newInput("", false, 80, "host, ip, country or network… (empty = all)"),
		limit:      newInput("50", true, 4, ""),
		focus:      ctlToggle,
		controls:   map[control]rect{},
		checkURL:   config.CheckURL,
		startRun:   engine.Start,
		exportTo:   ".",
	}
	if err := a.loadSaved(); err != nil {
		a.log.Warnf("could not read the previous results: %v", err)
	}
	return a
}

// Done reports whether the user asked to quit.
func (a *App) Done() bool { return a.quit }

// Run returns the latest run, or nil.
func (a *App) Run() *engine.Run { return a.run }

func (a *App) running() bool {
	if a.run == nil {
		return false
	}
	select {
	case <-a.run.Done():
		return false
	default:
		return true
	}
}

func (a *App) toast(bad bool, format string, args ...any) {
	a.toasts = append(a.toasts, toast{fmt.Sprintf(format, args...), bad, time.Now().Add(toastTime)})
	if len(a.toasts) > 3 {
		a.toasts = a.toasts[len(a.toasts)-3:]
	}
}

// loadSaved reads proxies.json of the output directory, if there is one.
func (a *App) loadSaved() error {
	saved, err := engine.LoadSaved(filepath.Join(a.cfg.Output.Path, "proxies.json"))
	if errors.Is(err, fs.ErrNotExist) {
		saved, err = nil, nil
	}
	if err != nil {
		return err
	}
	a.setSaved(saved)
	return nil
}

func (a *App) setSaved(saved []*proxy.Proxy) {
	a.saved = saved
	timed := slices.DeleteFunc(slices.Clone(saved), func(p *proxy.Proxy) bool { return p.Latency <= 0 })
	slices.SortStableFunc(timed, func(x, y *proxy.Proxy) int { return int(x.Latency - y.Latency) })
	a.savedFastest = timed[:min(len(timed), engine.TopKept)]
	a.savedAverage, a.savedMin, a.savedMax = 0, 0, 0
	if len(timed) > 0 {
		var sum time.Duration
		for _, p := range timed {
			sum += p.Latency
		}
		a.savedAverage = sum / time.Duration(len(timed))
		a.savedMin, a.savedMax = timed[0].Latency, timed[len(timed)-1].Latency
	}
}

// ── actions ──────────────────────────────────────────────────────────────────

func (a *App) toggle() {
	if a.running() {
		if !a.run.Snapshot().Stopped {
			a.run.Stop()
			a.toast(false, "stopping — saving what works")
		}
		return
	}

	// Read again, so that edits to the file apply without a restart.
	cfg, warnings, err := config.Load(a.configPath)
	if err != nil {
		a.toast(true, "%v", err)
		a.log.Errorf("%v", err)
		return
	}
	threads, err := strconv.Atoi(a.threads.String())
	if err != nil || threads < 1 || threads > maxThreads {
		a.toast(true, "threads must be 1–%d", maxThreads)
		return
	}
	cfg.Checking.MaxConcurrentChecks = threads
	if len(engine.SourcesOf(cfg)) == 0 {
		a.toast(true, "no sources are enabled in %s", a.configPath)
		return
	}
	for _, warning := range warnings {
		a.log.Warnf("%s", warning)
	}

	a.cfg = cfg
	for _, protocol := range proxy.Protocols {
		a.runEnabled[protocol] = cfg.Enabled(protocol)
	}
	a.announced = false
	a.sourceScroll, a.logScroll, a.resultScroll = 0, 0, 0
	a.results, a.searched = nil, false
	a.run = a.startRun(engine.Options{Config: cfg, Log: a.log})
	a.toast(false, "scan started ✿")
}

func (a *App) reload() {
	if a.running() {
		a.toast(true, "stop the scan before reloading")
		return
	}
	cfg, _, err := config.Load(a.configPath)
	if err != nil {
		a.toast(true, "%v", err)
		return
	}
	a.cfg = cfg
	a.threads = newInput(strconv.Itoa(cfg.Checking.MaxConcurrentChecks), true, 6, "")
	if err := a.loadSaved(); err != nil {
		a.toast(true, "could not read the results: %v", err)
		return
	}
	a.run = nil
	a.results, a.searched, a.sourceScroll = nil, false, 0
	a.toast(false, "reloaded — %s saved proxies", engine.Grouped(len(a.saved)))
}

func (a *App) protocolName() string {
	if a.protocol == 0 {
		return "all"
	}
	return proxy.Protocols[a.protocol-1].String()
}

func (a *App) cycleProtocol(step int) {
	n := len(proxy.Protocols) + 1
	a.protocol = (a.protocol + step + n) % n
}

// matches returns the working proxies that pass the search form, fastest first.
func (a *App) matches() (results []*proxy.Proxy, limited, ok bool) {
	limit, err := strconv.Atoi(a.limit.String())
	if err != nil || limit < 1 || limit > maxLimit {
		a.toast(true, "limit must be 1–%d", maxLimit)
		return nil, false, false
	}
	all := a.saved
	if a.run != nil {
		all = a.run.Working()
	}
	query := strings.ToLower(strings.TrimSpace(a.query.String()))
	for _, p := range all {
		if a.protocol != 0 && p.Protocol != proxy.Protocols[a.protocol-1] {
			continue
		}
		haystack := strings.ToLower(strings.Join([]string{
			p.Address(), exitIP(p), location(p),
			recordText(p.ASN, "autonomous_system_organization"),
		}, "\n"))
		if strings.Contains(haystack, query) {
			results = append(results, p)
		}
	}
	slices.SortStableFunc(results, func(x, y *proxy.Proxy) int { return int(x.Latency - y.Latency) })
	if len(results) > limit {
		return results[:limit], true, true
	}
	return results, false, true
}

func (a *App) search() {
	results, limited, ok := a.matches()
	if !ok {
		return
	}
	a.results, a.limited, a.searched = results, limited, true
	a.lastQuery = a.query.String()
	a.resultScroll = 0
}

// spreadsheetSafe keeps text from outside from being run as a formula.
func spreadsheetSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func writeCSV(w io.Writer, proxies []*proxy.Proxy) error {
	out := csv.NewWriter(w)
	out.Write([]string{"protocol", "username", "password", "host", "port", "timeout", "exit_ip",
		"country", "city", "asn", "organization"})
	for _, p := range proxies {
		timeout := ""
		if p.Latency > 0 {
			timeout = strconv.FormatFloat(p.Latency.Seconds(), 'f', 2, 64)
		}
		row := []string{
			p.Protocol.String(), p.Username, p.Password, p.Host, strconv.Itoa(int(p.Port)), timeout,
			exitIP(p), country(p), recordText(p.Geo, "city", "names", "en"),
			recordText(p.ASN, "autonomous_system_number"),
			recordText(p.ASN, "autonomous_system_organization"),
		}
		for i := range row {
			row[i] = spreadsheetSafe(row[i])
		}
		out.Write(row)
	}
	out.Flush()
	return out.Error()
}

func (a *App) export() {
	results, _, ok := a.matches()
	if !ok {
		return
	}
	if len(results) == 0 {
		a.toast(true, "nothing to export")
		return
	}
	name := "cutekit_export_" + time.Now().Format("20060102_150405") + ".csv"
	file, err := os.Create(filepath.Join(a.exportTo, name))
	if err == nil {
		err = errors.Join(writeCSV(file, results), file.Close())
	}
	if err != nil {
		a.toast(true, "export failed: %v", err)
		return
	}
	a.toast(false, "saved %d rows to %s", len(results), name)
}

// ── events ───────────────────────────────────────────────────────────────────

// Tick expires toasts and announces the end of a run.
func (a *App) Tick() {
	now := time.Now()
	a.toasts = slices.DeleteFunc(a.toasts, func(t toast) bool { return now.After(t.until) })
	if a.run == nil || a.announced || a.running() {
		return
	}
	a.announced = true
	s := a.run.Snapshot()
	switch {
	case s.Err != nil:
		a.toast(true, "scan failed: %v", s.Err)
	case s.Saved == 0:
		a.toast(true, "%s", s.Summary)
	default:
		a.toast(false, "saved %s %s ✿", engine.Grouped(s.Saved), engine.Plural(s.Saved, "proxy", "proxies"))
		if err := a.loadSaved(); err != nil {
			a.log.Warnf("could not read the results: %v", err)
		}
	}
}

// Handle applies a terminal event.
func (a *App) Handle(event tcell.Event) {
	switch ev := event.(type) {
	case *tcell.EventKey:
		a.key(ev)
	case *tcell.EventMouse:
		a.mouse(ev)
	}
}

// focusOrder lists the controls that can take focus right now.
func (a *App) focusOrder() []control {
	order := []control{ctlThreads, ctlToggle, ctlSources, ctlReload, ctlQuery, ctlProtocol, ctlLimit, ctlSearch}
	if a.running() {
		order = order[1:] // threads cannot change mid-run
	}
	if len(a.results) > 0 {
		order = append(order, ctlExport, ctlResults)
	}
	return order
}

func (a *App) moveFocus(step int) {
	order := a.focusOrder()
	i := slices.Index(order, a.focus)
	switch {
	case i >= 0:
		i = (i + step + len(order)) % len(order)
	case step > 0:
		i = 0
	default:
		i = len(order) - 1
	}
	a.focus = order[i]
	a.reveal = true
}

func (a *App) focusedInput() *textInput {
	switch a.focus {
	case ctlThreads:
		if !a.running() {
			return &a.threads
		}
	case ctlQuery:
		return &a.query
	case ctlLimit:
		return &a.limit
	}
	return nil
}

// leave handles q and Esc: stop the run first, then quit.
func (a *App) leave() {
	if a.running() && !a.run.Snapshot().Stopped {
		a.run.Stop()
		a.toast(false, "stopping — saving what works · q again to quit")
		return
	}
	a.quit = true
}

func (a *App) scrollPage(delta int) {
	a.scroll = max(0, min(a.scroll+delta, a.pageHeight-(a.height-1)))
}

func (a *App) key(ev *tcell.EventKey) {
	switch ev.Key() {
	case tcell.KeyCtrlC, tcell.KeyCtrlQ:
		a.quit = true
		return
	case tcell.KeyF5:
		a.toggle()
		return
	case tcell.KeyF6:
		a.reload()
		return
	case tcell.KeyF7:
		a.export()
		return
	case tcell.KeyF3:
		a.focus, a.reveal = ctlQuery, true
		return
	case tcell.KeyTab:
		a.moveFocus(1)
		return
	case tcell.KeyBacktab:
		a.moveFocus(-1)
		return
	}

	if input := a.focusedInput(); input != nil {
		switch ev.Key() {
		case tcell.KeyEscape:
			a.focus, a.reveal = ctlToggle, true
			return
		case tcell.KeyEnter:
			if a.focus == ctlThreads {
				a.toggle()
			} else {
				a.search()
			}
			return
		}
		if input.key(ev) {
			a.reveal = true
			return
		}
	}

	switch ev.Key() {
	case tcell.KeyEscape:
		a.leave()
	case tcell.KeyEnter:
		a.activate()
	case tcell.KeyLeft:
		if a.focus == ctlProtocol {
			a.cycleProtocol(-1)
		}
	case tcell.KeyRight:
		if a.focus == ctlProtocol {
			a.cycleProtocol(1)
		}
	case tcell.KeyUp, tcell.KeyDown:
		delta := 1
		if ev.Key() == tcell.KeyUp {
			delta = -1
		}
		switch {
		case a.focus == ctlSources:
			a.sourceScroll = max(0, a.sourceScroll+delta)
		case a.focus == ctlResults && len(a.results) > 0:
			a.resultScroll = max(0, a.resultScroll+delta*3)
		default:
			a.scrollPage(delta * 2)
		}
	case tcell.KeyPgUp:
		a.scrollPage(-(a.height - 3))
	case tcell.KeyPgDn:
		a.scrollPage(a.height - 3)
	case tcell.KeyHome:
		a.scroll = 0
	case tcell.KeyEnd:
		a.logScroll = 0
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q', 'Q':
			a.leave()
		case 'k':
			a.logScroll += 3
		case 'j':
			a.logScroll = max(0, a.logScroll-3)
		case ' ':
			a.activate()
		}
	}
}

func (a *App) activate() {
	for _, h := range a.hits {
		if h.id == a.focus {
			h.action()
			return
		}
	}
}

func (a *App) mouse(ev *tcell.EventMouse) {
	x, y := ev.Position()
	buttons := ev.Buttons()
	inPage := y < a.height-1
	pageY := y + a.scroll

	if buttons&(tcell.WheelUp|tcell.WheelDown) != 0 {
		delta := 3
		if buttons&tcell.WheelUp != 0 {
			delta = -3
		}
		for _, area := range a.areas {
			if !inPage || !area.r.contains(x, pageY) {
				continue
			}
			step := delta
			if area.reversed {
				step = -delta
			}
			// At either end, the wheel moves the page instead.
			if next := max(0, min(*area.offset+step, area.last)); next != *area.offset {
				*area.offset = next
				return
			}
		}
		a.scrollPage(delta)
		return
	}

	pressed := buttons&tcell.Button1 != 0
	click := pressed && !a.pressed
	a.pressed = pressed
	if !click || !inPage {
		return
	}
	// Later hits were drawn on top, such as the reload button on its panel.
	for i := len(a.hits) - 1; i >= 0; i-- {
		h := a.hits[i]
		if h.r.contains(x, pageY) {
			if h.id == ctlThreads && a.running() {
				return
			}
			a.focus = h.id
			if input := a.focusedInput(); input != nil {
				position := max(0, x-h.r.x-2) + input.offset
				input.cursor = min(len(input.value), position)
			}
			h.action()
			return
		}
	}
}

// ── drawing ──────────────────────────────────────────────────────────────────

// Draw paints the dashboard onto the screen.
func (a *App) Draw(screen tcell.Screen) {
	a.width, a.height = screen.Size()
	if a.width < 1 || a.height < 2 {
		return
	}
	page := a.page(a.width)
	a.pageHeight = page.height()
	view := a.height - 1

	if a.reveal {
		a.reveal = false
		if r, ok := a.controls[a.focus]; ok {
			if r.y < a.scroll {
				a.scroll = r.y - 1
			} else if r.y+r.h > a.scroll+view {
				a.scroll = r.y + r.h - view + 1
			}
		}
	}
	a.scrollPage(0)

	// Beside and below the page there is only the backdrop.
	empty := newCanvas(a.width)
	empty.grow(1)
	for row := range view {
		cells := empty.rows[0]
		if source := a.scroll + row; source < page.height() {
			cells = page.rows[source]
		}
		for col := range a.width {
			c := empty.rows[0][col]
			if col < len(cells) {
				c = cells[col]
				if !a.flat {
					c = decorate(cells, col, row, a.width, view)
				}
			}
			put(screen, col, row, c)
		}
	}
	a.drawScrollbar(screen, view)
	a.drawKeys(screen)
	a.drawToasts(screen)

	if a.cursorY >= a.scroll && a.cursorY < a.scroll+view && a.focusedInput() != nil {
		screen.ShowCursor(a.cursorX, a.cursorY-a.scroll)
	} else {
		screen.HideCursor()
	}
	screen.Show()
}

func put(screen tcell.Screen, x, y int, c cell) {
	if c.text == "" {
		return // covered by the wide character to the left
	}
	runes := []rune(c.text)
	screen.SetContent(x, y, runes[0], runes[1:], c.style)
}

func (a *App) drawScrollbar(screen tcell.Screen, view int) {
	size := view
	offset := 0
	if a.pageHeight > view {
		size = max(1, view*view/a.pageHeight)
		offset = a.scroll * (view - size) / (a.pageHeight - view)
	}
	for row := range view {
		back := colBg
		if !a.flat {
			back = backdrop(a.width-1, row, a.width, view)
		}
		thumb, style := ' ', tcell.StyleDefault.Background(back)
		if a.pageHeight > view && row >= offset && row < offset+size {
			thumb, style = '▐', style.Foreground(mix(colBorder, colAccent, 0.35))
		}
		screen.SetContent(a.width-1, row, thumb, nil, style)
	}
}

func (a *App) drawKeys(screen tcell.Screen) {
	c := newCanvas(a.width)
	c.back = colBg2
	c.grow(1)
	quit := "quit"
	if a.running() {
		quit = "stop"
	}
	x := 1
	for _, key := range [][2]string{
		{"q", quit}, {"^c", "quit"}, {"f5", "start / stop"}, {"f6", "reload"},
		{"f7", "export csv"}, {"f3", "search"}, {"j/k", "logs"},
	} {
		x += c.pill(x, 0, key[0], bold(colPink), colBg4, a.width-x) + 1
		x += c.text(x, 0, key[1], fg(colSoft), a.width-x) + 2
	}
	for col, cell := range c.rows[0] {
		put(screen, col, a.height-1, cell)
	}
}

func (a *App) drawToasts(screen tcell.Screen) {
	width := min(52, a.width-4)
	if width < 10 {
		return
	}
	bottom := a.height - 2
	for i := len(a.toasts) - 1; i >= 0; i-- {
		t := a.toasts[i]
		icon, border := "🌸 ", colAccent
		if t.bad {
			icon, border = "💧 ", colRed
		}
		lines := wrap(icon+t.text, width-6)
		height := len(lines) + 2
		if bottom-height < 0 {
			return
		}
		c := newCanvas(width)
		c.back = colBg3
		c.box(0, 0, width, height, border)
		for n, line := range lines {
			c.text(3, n+1, line, fg(colText), width-6)
		}
		left, top := a.width-width-2, bottom-height+1
		for row := range c.rows {
			for col, cell := range c.rows[row] {
				put(screen, left+col, top+row, cell)
			}
		}
		bottom = top - 1
	}
}
