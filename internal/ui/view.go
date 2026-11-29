package ui

import (
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"cutekit-proxy/internal/engine"
	"cutekit-proxy/internal/proxy"
)

const (
	version      = "3.0"
	maxPageWidth = 150
	// Below this terminal width the panels are stacked.
	wideFrom    = 120
	tableRows   = 10
	logRows     = 8
	resultsRows = 21 // seven results of three rows
)

var protocolBadges = map[proxy.Protocol]badgeColors{
	proxy.HTTP:   badgeSky,
	proxy.SOCKS4: badgePeach,
	proxy.SOCKS5: badgeLav,
}

func protocolTag(p proxy.Protocol) value { return tagged(p.String(), protocolBadges[p]) }

func speedTag(latency time.Duration) value {
	switch {
	case latency < time.Second:
		return tagged("fast", badgeMint)
	case latency < 3*time.Second:
		return tagged("ok", badgePeach)
	}
	return tagged("slow", badgeRed)
}

func millis(d time.Duration) string {
	if d <= 0 {
		return "—"
	}
	return engine.Grouped(int(d.Milliseconds())) + " ms"
}

// recordText reads a nested value of a database record, "" when absent.
func recordText(record map[string]any, path ...string) string {
	var current any = record
	for _, key := range path {
		table, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = table[key]
	}
	if current == nil {
		return ""
	}
	return fmt.Sprint(current)
}

func country(p *proxy.Proxy) string { return recordText(p.Geo, "country", "names", "en") }

func location(p *proxy.Proxy) string {
	city := recordText(p.Geo, "city", "names", "en")
	if name := country(p); city != "" && name != "" {
		return city + ", " + name
	} else if name != "" {
		return name
	}
	return city
}

func exitIP(p *proxy.Proxy) string {
	if p.ExitIP.IsValid() {
		return p.ExitIP.String()
	}
	return ""
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// sourceName shortens a source to what tells it apart.
func sourceName(source string) string {
	u, err := url.Parse(source)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return filepath.Base(filepath.FromSlash(source))
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	last := parts[len(parts)-1]
	if u.Host == "raw.githubusercontent.com" && len(parts) > 2 {
		return parts[0] + "/" + last
	}
	return strings.TrimSuffix(u.Host+"/"+last, "/")
}

// page lays the whole dashboard out on a canvas and records what can be clicked.
func (a *App) page(screenWidth int) *canvas {
	available := max(40, screenWidth-1) // one column for the scrollbar
	c := newCanvas(available)
	c.flat = a.flat
	pageWidth := min(available, maxPageWidth)
	x := (available-pageWidth)/2 + 2
	width := pageWidth - 4
	wide := screenWidth >= wideFrom

	a.hits = a.hits[:0]
	a.areas = a.areas[:0]
	a.controls = map[control]rect{}
	a.cursorX, a.cursorY = -1, -1

	view := a.view()
	y := 1
	y = a.drawHeader(c, x, y, width, wide, view)
	y = a.drawKeybar(c, x, y, width, view)
	sectionTitle(c, x, y, width, "✨", "overview")
	y += 2
	y = a.drawCards(c, x, y, width, wide, view)
	y = a.drawProgress(c, x, y, width, wide, view)
	y = a.drawPanels(c, x, y, width, wide, view)
	sectionTitle(c, x, y, width, "🌐", "working proxies")
	y += 2
	y = a.drawLatest(c, x, y, width, wide, view)
	sectionTitle(c, x, y, width, "📜", "logs")
	y += 2
	y = a.drawLogs(c, x, y, width)
	sectionTitle(c, x, y, width, "🔎", "search")
	y += 2
	y = a.drawSearch(c, x, y, width, wide)
	a.drawFooter(c, x, y, width)
	return c
}

func (a *App) register(id control, r rect, action func()) {
	a.controls[id] = r
	if action != nil {
		a.hits = append(a.hits, hit{r, id, action})
	}
}

func (a *App) drawHeader(c *canvas, x, y, width int, wide bool, v view) int {
	c.soft(x, y, 7, 3, func(col, _ int) tcell.Color {
		return mix(mix(colPink3, colAccent, 0.14), mix(colLav3, colLav, 0.14), float64(col-x)/6)
	})
	c.textCenter(x+1, y+1, 5, "🌸", fg(colPink))

	textX := x + 9
	logo := pixelLines("cutekit proxy")
	if textWidth(logo[0]) <= width-9 {
		for i, line := range logo {
			c.text(textX, y+i, line, fg(colPink), width-9)
		}
	} else {
		c.text(textX, y+1, "cutekit proxy", bold(colPink), width-9)
	}
	c.text(textX, y+3, "proxy dashboard · v"+version, fg(colDim), width-9)

	type chip struct {
		label string
		dot   tcell.Color
	}
	var chips []chip
	for _, protocol := range proxy.Protocols {
		dot := colDim
		switch {
		case a.cfg != nil && !a.cfg.Enabled(protocol):
			dot = colRed
		case v.working[protocol] > 0:
			dot = colMint
		}
		chips = append(chips, chip{protocol.String(), dot})
	}
	chips = append(chips, chip{v.status, v.statusColor})

	// The chips stand apart where there is room for it.
	gap := 1
	total := 0
	for _, ch := range chips {
		total += textWidth(ch.label) + 6
	}
	if wide && textX+textWidth(logo[0])+total+len(chips) > x+width {
		gap = 0
	}
	total += gap * (len(chips) - 1)
	cx, cy := x+width-total, y
	if !wide {
		cx, cy = x, y+5
	}
	for _, ch := range chips {
		w := textWidth(ch.label) + 6
		c.card(cx, cy, w, 3)
		c.text(cx+2, cy+1, "●", fg(ch.dot), 1)
		c.text(cx+4, cy+1, ch.label, fg(colSoft), w-5)
		cx += w + gap
	}

	y += 5
	if !wide {
		y += 3
	}
	c.line(x, y, width, colBorder)
	return y + 2
}

func (a *App) drawKeybar(c *canvas, x, y, width int, v view) int {
	c.card(x, y, width, 5)
	row := y + 2
	used := c.text(x+3, row, "🔑 test url", bold(colAccent), width-6)
	urlX := x + 3 + used + 2

	buttonRect := rect{x + width - 16, y + 1, 14, 3}
	inputRect := rect{buttonRect.x - 13, y + 1, 11, 3}
	labelX := inputRect.x - 9
	c.pill(urlX, row, " "+a.checkURL+" ", fg(colSoft), colHead, labelX-urlX-2)
	c.text(labelX, row, "threads", bold(colAccent), 7)

	cx, cy := a.threads.draw(c, inputRect, a.focus == ctlThreads, v.running)
	if a.focus == ctlThreads {
		a.cursorX, a.cursorY = cx, cy
	}
	a.register(ctlThreads, inputRect, func() {})

	label, colors := "start ✿", pinkButton
	switch {
	case v.stopping:
		label, colors = "stopping…", stopButton
	case v.running:
		label, colors = "stop ✕", stopButton
	}
	button(c, buttonRect, label, colWhite, colors, a.focus == ctlToggle)
	a.register(ctlToggle, buttonRect, a.toggle)
	return y + 6
}

func (a *App) drawCards(c *canvas, x, y, width int, wide bool, v view) int {
	perRow := 2
	if wide {
		perRow = 5
	}
	const height = 9
	space := width - (perRow - 1)
	for i, card := range v.cards {
		col, row := i%perRow, i/perRow
		w := space / perRow
		left := x + col*(w+1)
		if col < space%perRow {
			w++
		}
		left += min(col, space%perRow)
		top := y + row*height

		c.glowCard(left, top, w, height, card.color)
		inner := w - 6
		c.text(left+3, top+1, strings.ToUpper(card.label), bold(colDim), inner)
		// A number there is nothing to show for yet stays in the background.
		color := card.color
		if card.value == "—" {
			color = mix(color, colCard, 0.55)
		}
		if lines := pixelLines(card.value); lines != nil && textWidth(lines[0]) <= w-4 {
			// A number that only just misses may use some of the padding.
			offset := 3
			if textWidth(lines[0]) > inner {
				offset = 2
			}
			for n, line := range lines {
				c.text(left+offset, top+3+n, line, fg(color), w-4)
			}
		} else {
			c.text(left+3, top+4, card.value, bold(color), inner)
		}
		c.text(left+3, top+6, card.sub, fg(colDim), inner)
		if card.bar {
			c.bar(left+3, top+7, inner, 0, card.ratio, colLav, colLav)
		}
	}
	rows := (len(v.cards) + perRow - 1) / perRow
	return y + rows*height + 1
}

func (a *App) drawProgress(c *canvas, x, y, width int, wide bool, v view) int {
	head := 3
	if !wide {
		head = 4 // the stages move to a line of their own
	}
	r := rect{x, y, width, head + len(v.progress) + 3}
	panelBox(c, r, "📊 progress")

	stageX, stageY := x+18, y+1
	if !wide {
		stageX, stageY = x+2, y+3
	}
	for i, name := range []string{"scrape", "check", "save"} {
		if i > 0 {
			stageX += c.text(stageX, stageY, "──", fg(colBorder), 2)
		}
		if v.stage == i {
			stageX += c.pill(stageX, stageY, name, bold(colWhite), mix(colPink3, colAccent, 0.35), 8)
		} else {
			stageX += c.text(stageX, stageY, " "+name+" ", fg(colDim), 8)
		}
	}
	c.textRight(x+width-2, y+1, v.timing, fg(colSoft))

	row := y + head
	labelWidth, countWidth := 8, 19
	barX := x + 2 + labelWidth
	barWidth := max(4, width-4-labelWidth-countWidth-18)
	countRight := barX + barWidth + 2 + countWidth
	c.textRight(countRight, row, strings.ToUpper(v.countTitle), bold(colDim))
	c.textRight(countRight+9, row, strings.ToUpper(v.workingTitle), bold(colDim))
	row++
	for _, p := range v.progress {
		c.text(x+2, row, p.label, bold(colSoft), labelWidth)
		c.bar(barX, row, barWidth, p.good, p.part, colMint, colLav)
		c.textRight(countRight, row, p.count, fg(colSoft))
		c.textRight(countRight+9, row, p.working, bold(colMint))
		c.textRight(countRight+16, row, p.percent, fg(colDim))
		row++
	}
	col := x + 2
	for _, db := range v.databases {
		col += c.text(col, row, db.label+" ", fg(colDim), width-4)
		col += c.badge(col, row, db.state, db.colors, x+width-col-2) + 3
	}
	return y + r.h + 1
}

func (a *App) drawPanels(c *canvas, x, y, width int, wide bool, v view) int {
	const height = 3 + 1 + tableRows + 1
	left, right := rect{x, y, width, height}, rect{x, y + height + 1, width, height}
	if wide {
		half := (width - 2) / 2
		left.w = half
		right = rect{x + half + 2, y, width - half - 2, height}
	}

	row := panelBox(c, left, "📦 sources")
	last := max(0, len(v.sources)-tableRows)
	a.sourceScroll = max(0, min(a.sourceScroll, last))
	if last > 0 {
		color := colDim
		if a.focus == ctlSources {
			color = colPink
		}
		c.textRight(left.x+left.w-3, left.y+1, fmt.Sprintf("%d–%d of %d ↕",
			a.sourceScroll+1, a.sourceScroll+tableRows, len(v.sources)), fg(color))
	}
	if len(v.sources) == 0 {
		emptyState(c, left.x, row, left.w, tableRows+1, "🌿", "no sources in config.toml")
	} else {
		rows := make([][]value, len(v.sources))
		for i, s := range v.sources {
			status, found := tagged("wait", badgePeach), "—"
			switch s.Status {
			case engine.Fetched:
				status, found = tagged("on", badgeMint), engine.Grouped(s.Found)
			case engine.Failed:
				status, found = tagged("off", badgeRed), "0"
			}
			rows[i] = []value{
				strong(sourceName(s.URL), colPink), protocolTag(s.Protocol),
				plain(found, colSoft), status,
			}
		}
		table(c, left.x+1, row, left.w-2,
			[]column{{"name", 9}, {"type", 4}, {"found", 3}, {"status", 3}},
			rows, a.sourceScroll, tableRows)
	}
	area := rect{left.x, row, left.w, tableRows + 1}
	a.areas = append(a.areas, scrollArea{r: area, offset: &a.sourceScroll, last: last})
	a.register(ctlSources, left, func() {})

	row = panelBox(c, right, "⚡ fastest proxies")
	reload := rect{right.x + right.w - 14, right.y + 1, 12, 1}
	button(c, reload, "reload ↺", colSoft, ghostButton, a.focus == ctlReload)
	a.register(ctlReload, reload, a.reload)
	if len(v.fastest) == 0 {
		emptyState(c, right.x, row, right.w, tableRows+1, "🌸", "no proxies yet")
	} else {
		rows := make([][]value, len(v.fastest))
		for i, p := range v.fastest {
			rows[i] = []value{
				plain(p.Address(), colPink), protocolTag(p.Protocol),
				plain(millis(p.Latency), colSoft),
			}
		}
		table(c, right.x+1, row, right.w-2,
			[]column{{"proxy", 5}, {"type", 3}, {"ping", 2}}, rows, 0, tableRows)
	}
	return right.y + right.h + 1
}

func (a *App) drawLatest(c *canvas, x, y, width int, wide bool, v view) int {
	if len(v.latest) == 0 {
		c.card(x, y, width, 8)
		emptyState(c, x, y+1, width, 6, "💤", "nothing checked yet")
		return y + 9
	}
	columns := []column{{"host", 5}, {"port", 2}, {"protocol", 3}, {"ping", 3}}
	if wide {
		columns = append(columns, column{"exit ip", 5}, column{"country", 5})
	} else {
		columns = append(columns, column{"country", 4})
	}
	columns = append(columns, column{"status", 2})

	rows := make([][]value, len(v.latest))
	for i, p := range v.latest {
		row := []value{
			plain(p.Host, colSoft), plain(fmt.Sprint(p.Port), colSoft),
			protocolTag(p.Protocol), plain(millis(p.Latency), colSoft),
		}
		if wide {
			row = append(row, plain(orDash(exitIP(p)), colSoft))
		}
		rows[i] = append(row, plain(orDash(country(p)), colDim), speedTag(p.Latency))
	}
	height := len(rows) + 3
	c.card(x, y, width, height)
	c.head(x, y, width, 2)
	table(c, x+1, y+1, width-2, columns, rows, 0, len(rows))
	return y + height + 1
}

func (a *App) drawLogs(c *canvas, x, y, width int) int {
	r := rect{x, y, width, logRows + 2}
	c.card(r.x, r.y, r.w, r.h)

	var entries []engine.Entry
	if a.log != nil {
		entries = a.log.Entries()
	}
	textSpace := width - 4 - 10
	type line struct {
		stamp, text string
		level       engine.Level
	}
	// Only as many entries as can be scrolled to are wrapped.
	var lines []line
	// One screen of margin tells whether there is more to scroll to.
	for i := len(entries) - 1; i >= 0 && len(lines) < a.logScroll+2*logRows; i-- {
		e := entries[i]
		prefix := map[engine.Level]string{engine.Warn: "warning: ", engine.Error: "error: ", engine.Debug: "debug: "}[e.Level]
		wrapped := wrap(prefix+e.Text, textSpace)
		for n := len(wrapped) - 1; n >= 0; n-- {
			stamp := ""
			if n == 0 {
				stamp = e.Time.Format("15:04:05")
			}
			lines = append(lines, line{stamp, wrapped[n], e.Level})
		}
	}
	// lines runs from the newest to the oldest.
	a.logScroll = max(0, min(a.logScroll, len(lines)-logRows))
	if len(lines) == 0 {
		emptyState(c, x, y+1, width, logRows, "🍵", "no logs yet")
	} else {
		shown := min(logRows, len(lines)-a.logScroll)
		for i := range shown {
			l := lines[a.logScroll+shown-1-i]
			color := map[engine.Level]tcell.Color{
				engine.Debug: colDim, engine.Info: colSoft, engine.Warn: colPeach, engine.Error: colRed,
			}[l.level]
			c.text(x+2, y+1+i, l.stamp, fg(colDim), 8)
			c.text(x+12, y+1+i, l.text, fg(color), textSpace)
		}
	}
	if a.logScroll > 0 {
		c.textRight(x+width-2, y+r.h-1, " end ↓ latest ", fg(colPink))
	}
	a.areas = append(a.areas, scrollArea{
		r: r, offset: &a.logScroll, last: max(0, len(lines)-logRows), reversed: true,
	})
	return y + r.h + 1
}

func (a *App) drawSearch(c *canvas, x, y, width int, wide bool) int {
	resultsHeight := 4
	if len(a.results) > 0 {
		resultsHeight = min(len(a.results)*3-1, resultsRows)
	}
	height := 1 + 4 + 1 + resultsHeight + 1
	if len(a.results) > 0 {
		height += 2
	}
	c.card(x, y, width, height)
	c.head(x, y, width, 5)

	searchRect := rect{x + width - 16, y + 2, 14, 3}
	limitRect := rect{searchRect.x - 12, y + 2, 11, 3}
	protocolRect := rect{limitRect.x - 16, y + 2, 15, 3}
	queryRect := rect{x + 2, y + 2, protocolRect.x - x - 3, 3}

	c.text(queryRect.x+1, y+1, "QUERY", bold(colDim), queryRect.w)
	c.text(protocolRect.x+1, y+1, "PROTOCOL", bold(colDim), protocolRect.w)
	c.text(limitRect.x+1, y+1, "LIMIT", bold(colDim), limitRect.w)

	for _, field := range []struct {
		id    control
		input *textInput
		r     rect
	}{{ctlQuery, &a.query, queryRect}, {ctlLimit, &a.limit, limitRect}} {
		cx, cy := field.input.draw(c, field.r, a.focus == field.id, false)
		if a.focus == field.id {
			a.cursorX, a.cursorY = cx, cy
		}
		a.register(field.id, field.r, func() {})
	}

	border := colBorder
	if a.focus == ctlProtocol {
		border = colAccent
	}
	c.box(protocolRect.x, protocolRect.y, protocolRect.w, 3, border)
	c.text(protocolRect.x+2, protocolRect.y+1, a.protocolName(), fg(colText), protocolRect.w-6)
	c.textRight(protocolRect.x+protocolRect.w-2, protocolRect.y+1, "▼", fg(colDim))
	a.register(ctlProtocol, protocolRect, func() { a.cycleProtocol(1) })

	button(c, searchRect, "search 🌸", colWhite, pinkButton, a.focus == ctlSearch)
	a.register(ctlSearch, searchRect, a.search)

	row := y + 6

	if len(a.results) == 0 {
		icon, message := "🍵", "awaiting query…"
		if a.searched {
			icon, message = "🔍", "nothing found"
		}
		emptyState(c, x, row, width, resultsHeight, icon, message)
		return y + height + 1
	}

	count := fmt.Sprintf("%d %s", len(a.results), engine.Plural(len(a.results), "result", "results"))
	if a.limited {
		count += " · limited"
	}
	c.badge(x+2, row, count, badgeMint, width-24)
	export := rect{x + width - 18, row, 16, 1}
	button(c, export, "export csv ↓", colWhite, mintButton, a.focus == ctlExport)
	a.register(ctlExport, export, a.export)
	row++
	separatorColor := colBorder
	if a.focus == ctlResults {
		separatorColor = colAccent
	}
	c.line(x+1, row, width-2, separatorColor)
	row++
	a.register(ctlResults, rect{x, row - 1, width, resultsHeight + 1}, func() {})

	// Results are drawn on a canvas of their own and a window of it copied.
	total := len(a.results)*3 - 1
	a.resultScroll = max(0, min(a.resultScroll, total-resultsHeight))
	query := strings.ToLower(strings.TrimSpace(a.lastQuery))
	first := a.resultScroll / 3
	for i := first; i < len(a.results) && i*3 < a.resultScroll+resultsHeight; i++ {
		p := a.results[i]
		fields := []struct {
			name, text string
			width      int
		}{
			{"HOST", p.Host, 18}, {"PORT", fmt.Sprint(p.Port), 6},
			{"PING", millis(p.Latency), 10}, {"EXIT IP", orDash(exitIP(p)), 17},
		}
		if wide {
			fields = append(fields,
				struct {
					name, text string
					width      int
				}{"LOCATION", orDash(location(p)), 28},
				struct {
					name, text string
					width      int
				}{"NETWORK", orDash(recordText(p.ASN, "autonomous_system_organization")), 30})
		}
		col := x + 2
		badgeWidth := len(p.Protocol.String()) + 2
		right := x + width - 3 - badgeWidth
		nameRow, valueRow := i*3-a.resultScroll, i*3+1-a.resultScroll
		visible := func(offset int) bool { return offset >= 0 && offset < resultsHeight }
		for _, f := range fields {
			space := min(f.width, right-col)
			if space < 3 {
				break
			}
			if visible(nameRow) {
				c.text(col, row+nameRow, f.name, bold(colDim), space)
			}
			if visible(valueRow) {
				style := fg(colSoft)
				if query != "" && strings.Contains(strings.ToLower(f.text), query) {
					style = bold(colPink)
				}
				c.text(col, row+valueRow, f.text, style, space)
			}
			col += f.width + 2
		}
		if visible(nameRow) {
			c.badge(x+width-2-badgeWidth, row+nameRow, p.Protocol.String(), protocolBadges[p.Protocol], badgeWidth)
		}
		if separator := i*3 + 2 - a.resultScroll; visible(separator) && i < len(a.results)-1 {
			c.line(x+1, row+separator, width-2, mix(colCard, colBorder, 0.8))
		}
	}
	a.areas = append(a.areas, scrollArea{
		r: rect{x, row, width, resultsHeight}, offset: &a.resultScroll, last: max(0, total-resultsHeight),
	})
	return y + height + 1
}

func (a *App) drawFooter(c *canvas, x, y, width int) {
	c.line(x, y, width, colBorder)
	now := time.Now()
	c.text(x, y+1, fmt.Sprintf("cutekit proxy ✿ %d", now.Year()), fg(colDim), width/3)
	c.textCenter(x+width/3, y+1, width/3, "env: "+runtime.Version(), fg(colDim))
	c.textRight(x+width, y+1, "updated "+now.Format("15:04:05"), fg(colDim))
	c.grow(y + 3)
}
