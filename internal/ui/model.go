package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"cutekit-proxy/internal/engine"
	"cutekit-proxy/internal/proxy"
)

type card struct {
	label, value, sub string
	color             tcell.Color
	bar               bool
	ratio             float64
}

type progressRow struct {
	label                   string
	good, part              float64
	count, working, percent string
}

type databaseBadge struct {
	label, state string
	colors       badgeColors
}

// view is everything the page shows, taken from the current run or, without
// one, from the output of an earlier run.
type view struct {
	running, stopping bool
	status            string
	statusColor       tcell.Color
	cards             []card
	working           [3]int

	stage                    int // 0 scrape, 1 check, 2 save, -1 none
	timing                   string
	countTitle, workingTitle string
	progress                 []progressRow
	databases                []databaseBadge

	sources []engine.SourceState
	fastest []*proxy.Proxy
	latest  []*proxy.Proxy
}

func ratio(part, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(part) / float64(total)
}

func percent(part, total int) string {
	if total == 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", 100*ratio(part, total))
}

func pingCard(average, fastest, slowest time.Duration) card {
	c := card{label: "avg ping", value: "—", sub: "ms", color: colSky}
	if average > 0 {
		c.value = engine.Grouped(int(average.Milliseconds()))
		c.sub = fmt.Sprintf("ms · %s – %s",
			engine.Grouped(int(fastest.Milliseconds())), engine.Grouped(int(slowest.Milliseconds())))
	}
	return c
}

func (a *App) view() view {
	if a.run == nil {
		return a.savedView()
	}
	return a.runView(a.run.Snapshot())
}

func (a *App) savedView() view {
	v := view{
		status: "idle", statusColor: colDim, stage: -1,
		countTitle: "Sources", workingTitle: "Saved",
		fastest: a.savedFastest, latest: a.savedFastest,
	}
	for _, p := range a.saved {
		v.working[p.Protocol]++
	}
	saved := card{label: "working", value: "—", sub: "this run", color: colMint}
	if len(a.saved) > 0 {
		saved.value, saved.sub = engine.Grouped(len(a.saved)), "from the last save"
	}
	v.cards = []card{
		{label: "scraped", value: "—", sub: "not started", color: colPink},
		{label: "checked", value: "—", sub: "not started", color: colLav, bar: true},
		saved,
		{label: "dead", value: "—", sub: "failed check", color: colRed},
		pingCard(a.savedAverage, a.savedMin, a.savedMax),
	}
	if a.cfg != nil {
		v.sources = engine.SourcesOf(a.cfg)
		v.databases = []databaseBadge{
			idleDatabase("asn db", a.cfg.ASNEnabled()),
			idleDatabase("geo db", a.cfg.GeoEnabled()),
		}
		var total int
		for _, protocol := range proxy.Protocols {
			if !a.cfg.Enabled(protocol) {
				continue
			}
			n := len(a.cfg.Group(protocol).URLs)
			total += n
			v.progress = append(v.progress, progressRow{
				label: strings.ToUpper(protocol.String()), count: fmt.Sprint(n),
				working: engine.Grouped(v.working[protocol]), percent: "—",
			})
		}
		v.progress = append(v.progress, progressRow{
			label: "ALL", count: fmt.Sprint(total), working: engine.Grouped(len(a.saved)), percent: "—",
		})
	}
	return v
}

func idleDatabase(label string, enabled bool) databaseBadge {
	if !enabled {
		return databaseBadge{label, "off", badgeRed}
	}
	return databaseBadge{label, "waiting", badgePeach}
}

func (a *App) runView(s engine.Snapshot) view {
	v := view{
		running: !s.Done, stopping: !s.Done && s.Stopped,
		fastest: s.Fastest, latest: s.Latest, sources: s.Sources,
		countTitle: "Checked", workingTitle: "Working",
	}
	for _, protocol := range proxy.Protocols {
		v.working[protocol] = s.Protocols[protocol].Working
	}

	switch {
	case s.Done && s.Err != nil:
		v.status, v.statusColor, v.stage = "error", colRed, -1
	case s.Done && s.Stopped:
		v.status, v.statusColor, v.stage = "stopped", colRed, -1
	case s.Done:
		v.status, v.statusColor, v.stage = "done", colMint, -1
	case s.Stage == engine.Saving:
		v.status, v.statusColor, v.stage = "saving…", colLav, 2
	case s.Stopped:
		v.status, v.statusColor, v.stage = "stopping…", colRed, -1
	case s.Stage == engine.Checking:
		v.status, v.statusColor, v.stage = "checking…", colMint, 1
	default:
		v.status, v.statusColor, v.stage = "scraping…", colPeach, 0
	}
	// The dot blinks while work is going on, like the web pulse.
	if !s.Done && time.Now().UnixMilli()/650%2 == 1 {
		v.statusColor = colBorder
	}

	total := s.Total
	checked := card{label: "checked", value: engine.Grouped(total.Checked), color: colLav, bar: true,
		ratio: ratio(total.Checked, total.Total),
		sub:   fmt.Sprintf("%.0f%% of %s", 100*ratio(total.Checked, total.Total), engine.Grouped(total.Total))}
	alive := card{label: "working", value: engine.Grouped(total.Working), color: colMint, sub: "this run"}
	if total.Checked > 0 {
		alive.sub = percent(total.Working, total.Checked) + " hit rate"
	}
	dead := card{label: "dead", value: engine.Grouped(total.Checked - total.Working), color: colRed, sub: "failed check"}
	v.cards = []card{
		{label: "scraped", value: engine.Grouped(total.Total), color: colPink,
			sub: fmt.Sprintf("%d / %d sources", total.SourcesDone, total.SourcesTotal)},
		checked, alive, dead,
		pingCard(s.AvgLatency, s.MinLatency, s.MaxLatency),
	}

	timing := []string{engine.Clock(int(s.Elapsed.Seconds()))}
	if s.PerSecond > 0 {
		timing = append([]string{engine.Grouped(s.PerSecond) + " checks/s"}, timing...)
	}
	if s.Left >= 0 {
		timing = append(timing, "~"+engine.Clock(s.Left)+" left")
	}
	v.timing = strings.Join(timing, " · ")

	scraping := s.Stage == engine.Scraping && !s.Done
	if scraping {
		v.countTitle, v.workingTitle = "Sources", "Found"
	}
	row := func(label string, c engine.Counts) progressRow {
		if scraping {
			return progressRow{
				label: label, part: ratio(c.SourcesDone, c.SourcesTotal),
				count:   fmt.Sprintf("%d / %d", c.SourcesDone, c.SourcesTotal),
				working: engine.Grouped(c.Total),
			}
		}
		return progressRow{
			label: label, good: ratio(c.Working, c.Total), part: ratio(c.Checked, c.Total),
			count:   engine.Grouped(c.Checked) + " / " + engine.Grouped(c.Total),
			working: engine.Grouped(c.Working), percent: percent(c.Working, c.Checked),
		}
	}
	for _, protocol := range proxy.Protocols {
		if a.runEnabled[protocol] {
			v.progress = append(v.progress, row(strings.ToUpper(protocol.String()), s.Protocols[protocol]))
		}
	}
	v.progress = append(v.progress, row("ALL", total))

	for db, label := range []string{"asn db", "geo db"} {
		state := s.Databases[db]
		b := databaseBadge{label, "waiting", badgePeach}
		switch {
		case !state.Enabled:
			b.state, b.colors = "off", badgeRed
		case state.Done && state.OK:
			b.state, b.colors = "ready", badgeMint
		case state.Done:
			b.state, b.colors = "failed", badgeRed
		case s.Done:
			b.state = "skipped"
		case state.Total > 0:
			b.state = fmt.Sprintf("downloading %d%%", state.Downloaded*100/state.Total)
		case state.Downloaded > 0:
			b.state = fmt.Sprintf("downloading %d MB", state.Downloaded/1_000_000)
		}
		v.databases = append(v.databases, b)
	}
	return v
}
