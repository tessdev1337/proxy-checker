// Package engine runs one pass: scrape the sources, check every proxy found
// and save the working ones.
package engine

import (
	"context"
	"crypto/tls"
	"fmt"
	"math/rand/v2"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"

	"cutekit-proxy/internal/config"
	"cutekit-proxy/internal/proxy"
)

const (
	// Checking can take many minutes, and silence looks exactly like a hang.
	progressInterval = 30 * time.Second
	// Until the first checks time out, only the quick ones have finished, so
	// an earlier estimate of the time left would be far too long.
	minTimeForSpeed = 15 * time.Second
	// TopKept is how many of the fastest and latest proxies a snapshot holds.
	TopKept = 10
)

// Stage is what a run is doing.
type Stage int

// Stages, in order.
const (
	Scraping Stage = iota
	Checking
	Saving
	Finished
)

// Options configure a run.
type Options struct {
	Config      *config.Config
	Log         *Logger
	LogProgress bool // log a progress line periodically while checking

	// The rest is only changed by tests.
	CheckURL     string
	CheckTLS     *tls.Config
	CacheDir     string
	DatabaseURLs [2]string
}

// Counts is the progress of one protocol.
type Counts struct {
	SourcesTotal int
	SourcesDone  int
	Total        int
	Checked      int
	Working      int
}

// Add sums two counts.
func (c Counts) Add(o Counts) Counts {
	return Counts{
		c.SourcesTotal + o.SourcesTotal,
		c.SourcesDone + o.SourcesDone,
		c.Total + o.Total,
		c.Checked + o.Checked,
		c.Working + o.Working,
	}
}

// SourceStatus is how far a source got.
type SourceStatus int

// Source states.
const (
	Pending SourceStatus = iota
	Fetched
	Failed
)

// SourceState is the progress of one source.
type SourceState struct {
	URL      string
	Protocol proxy.Protocol
	Status   SourceStatus
	Found    int
}

// Snapshot is a consistent copy of a run's progress.
type Snapshot struct {
	Stage      Stage
	Stopped    bool // stopped before everything was checked
	Done       bool
	Elapsed    time.Duration
	Protocols  [3]Counts
	Total      Counts
	Sources    []SourceState
	Fastest    []*proxy.Proxy
	Latest     []*proxy.Proxy // newest first
	AvgLatency time.Duration
	MinLatency time.Duration
	MaxLatency time.Duration
	PerSecond  int // checks per second; 0 while unknown
	Left       int // seconds left; -1 while unknown
	Saved      int
	Summary    string
	Err        error
	Databases  [2]DBState
}

// Run is one pass in progress. Its methods are safe to call from any goroutine.
type Run struct {
	opts   Options
	log    *Logger
	cancel context.CancelFunc
	done   chan struct{}

	mu            sync.Mutex
	stage         Stage
	stopped       bool
	started       time.Time
	finished      time.Time
	checkingSince time.Time
	checkingEnded time.Time
	counts        [3]Counts
	sources       []SourceState
	working       []*proxy.Proxy
	fastest       []*proxy.Proxy
	latencySum    time.Duration
	minLatency    time.Duration
	maxLatency    time.Duration
	saved         int
	summary       string
	err           error
	databases     [2]DBState
}

// SourcesOf lists the sources a config would fetch, all pending.
func SourcesOf(c *config.Config) []SourceState {
	var sources []SourceState
	for _, protocol := range proxy.Protocols {
		if c.Enabled(protocol) {
			for _, source := range c.Group(protocol).URLs {
				sources = append(sources, SourceState{URL: source.URL, Protocol: protocol})
			}
		}
	}
	return sources
}

// Start begins a run in the background.
func Start(opts Options) *Run {
	if opts.CheckURL == "" {
		opts.CheckURL = config.CheckURL
	}
	if opts.DatabaseURLs == [2]string{} {
		opts.DatabaseURLs = databaseURLs
	}
	if opts.Log == nil {
		opts.Log = NewLogger(nil)
	}
	opts.Log.SetDebug(opts.Config.Debug)

	ctx, cancel := context.WithCancel(context.Background())
	r := &Run{
		opts:    opts,
		log:     opts.Log,
		cancel:  cancel,
		done:    make(chan struct{}),
		started: time.Now(),
		sources: SourcesOf(opts.Config),
	}
	for _, s := range r.sources {
		r.counts[s.Protocol].SourcesTotal++
	}
	r.databases[ASNDB].Enabled = opts.Config.ASNEnabled()
	r.databases[GeoDB].Enabled = opts.Config.GeoEnabled()

	go func() {
		defer close(r.done)
		defer cancel()
		err := r.run(ctx)

		r.mu.Lock()
		defer r.mu.Unlock()
		if err != nil {
			r.err = err
			r.log.Errorf("%v", err)
		}
		r.stage = Finished
		r.finished = time.Now()
	}()
	return r
}

// Stop ends scraping and checking early. What works so far is still saved.
func (r *Run) Stop() {
	r.mu.Lock()
	// Everything is checked by the time saving starts.
	if r.stage < Saving {
		r.stopped = true
	}
	r.mu.Unlock()
	r.cancel()
}

// Done is closed when the run is over.
func (r *Run) Done() <-chan struct{} { return r.done }

// Wait blocks until the run is over.
func (r *Run) Wait() { <-r.done }

// Working returns the proxies that passed so far.
func (r *Run) Working() []*proxy.Proxy {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.working)
}

// Snapshot copies the current progress.
func (r *Run) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now()
	s := Snapshot{
		Stage:     r.stage,
		Stopped:   r.stopped,
		Done:      r.stage == Finished,
		Protocols: r.counts,
		Sources:   slices.Clone(r.sources),
		Fastest:   slices.Clone(r.fastest),
		Saved:     r.saved,
		Summary:   r.summary,
		Err:       r.err,
		Databases: r.databases,
		Left:      -1,
	}
	if !r.finished.IsZero() {
		now = r.finished
	}
	s.Elapsed = now.Sub(r.started)
	for _, c := range r.counts {
		s.Total = s.Total.Add(c)
	}
	for i := len(r.working) - 1; i >= 0 && len(s.Latest) < TopKept; i-- {
		s.Latest = append(s.Latest, r.working[i])
	}
	if n := len(r.working); n > 0 {
		s.AvgLatency = r.latencySum / time.Duration(n)
		s.MinLatency, s.MaxLatency = r.minLatency, r.maxLatency
	}
	if r.stage == Checking {
		spent := time.Since(r.checkingSince)
		if spent >= minTimeForSpeed && s.Total.Checked > 0 {
			s.PerSecond = int(float64(s.Total.Checked) / spent.Seconds())
			left := float64(s.Total.Total-s.Total.Checked) * spent.Seconds() / float64(s.Total.Checked)
			s.Left = int(left + 0.999)
		}
	}
	return s
}

func (r *Run) setStage(stage Stage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stage = stage
	if stage == Checking {
		r.checkingSince = time.Now()
	}
}

func (r *Run) run(ctx context.Context) error {
	c := r.opts.Config
	transport, err := newTransport(c)
	if err != nil {
		return err
	}
	defer transport.CloseIdleConnections()

	// The databases download while scraping rather than while checking, so the
	// download does not compete with the checks and skew their timeouts.
	var downloads sync.WaitGroup
	downloads.Go(func() { r.downloadDatabases(ctx, transport) })
	scraped := r.scrape(ctx, &http.Client{Transport: transport, Timeout: c.Scraping.Timeout.Duration()})
	downloads.Wait()

	var found [3]int
	for _, p := range scraped {
		found[p.Protocol]++
	}

	if err := r.check(ctx, scraped); err != nil {
		return err
	}

	r.mu.Lock()
	working := slices.Clone(r.working)
	stopped := r.stopped
	if len(working) > 0 {
		r.stage = Saving
	}
	r.mu.Unlock()

	var message string
	if len(working) == 0 {
		message = "No proxies to save - previous results left untouched"
		r.log.Warnf("%s", message)
	} else {
		var saved [3]int
		for _, p := range working {
			saved[p.Protocol]++
		}
		location, err := Save(c, working, r.log)
		if err != nil {
			return fmt.Errorf("failed to save: %w", err)
		}
		message = summary(c, found, saved, location, stopped)
		r.log.Infof("%s", message)
	}

	r.mu.Lock()
	r.saved = len(working)
	r.summary = message
	r.mu.Unlock()
	return nil
}

func (r *Run) downloadDatabases(ctx context.Context, transport *http.Transport) {
	var group sync.WaitGroup
	for _, db := range []DB{ASNDB, GeoDB} {
		if !r.databases[db].Enabled {
			continue
		}
		group.Go(func() {
			path, err := r.databasePath(db)
			if err == nil {
				d := downloader{
					client:    &http.Client{Transport: transport},
					userAgent: r.opts.Config.Scraping.UserAgent,
					url:       r.opts.DatabaseURLs[db],
					path:      path,
					log:       r.log,
					mu:        &r.mu,
					state:     &r.databases[db],
				}
				err = d.run(ctx, db)
			}
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				r.log.Warnf("failed to download %s database: %v", db.Name(), err)
			}
			r.mu.Lock()
			r.databases[db].Done = true
			r.databases[db].OK = err == nil
			r.mu.Unlock()
		})
	}
	group.Wait()
}

func (r *Run) databasePath(db DB) (string, error) {
	directory := r.opts.CacheDir
	if directory == "" {
		var err error
		if directory, err = DefaultCacheDir(); err != nil {
			return "", err
		}
	}
	return filepath.Join(directory, db.fileName()), nil
}

func (r *Run) scrape(ctx context.Context, client *http.Client) []*proxy.Proxy {
	c := r.opts.Config
	r.log.Infof("Scraping %d %s", len(r.sources), Plural(len(r.sources), "source", "sources"))

	var (
		mu     sync.Mutex
		unique = make(map[proxy.Key]struct{})
		group  sync.WaitGroup
		index  int
	)
	for _, protocol := range proxy.Protocols {
		if !c.Enabled(protocol) {
			continue
		}
		for _, source := range c.Group(protocol).URLs {
			i := index
			index++
			group.Go(func() {
				text, err := fetchSource(ctx, client, source, c.Scraping.UserAgent, c.Scraping.MaxProxiesPerSource)
				if ctx.Err() != nil {
					return
				}
				var found map[proxy.Key]struct{}
				if err == nil {
					found, err = parseSource(c, text, protocol)
					switch {
					case err != nil:
						r.log.Warnf("%s: too many proxies (> %d) - skipped", source.URL, c.Scraping.MaxProxiesPerSource)
						found = nil
					case len(found) == 0:
						r.log.Warnf("%s: no proxies found", source.URL)
					}
				} else {
					r.log.Warnf("%s: %v", source.URL, err)
				}

				// One lock around both, so totals never run behind each other.
				mu.Lock()
				defer mu.Unlock()
				var added [3]int
				for key := range found {
					if _, seen := unique[key]; !seen {
						unique[key] = struct{}{}
						added[key.Protocol]++
					}
				}

				r.mu.Lock()
				defer r.mu.Unlock()
				r.counts[protocol].SourcesDone++
				r.sources[i].Found = len(found)
				r.sources[i].Status = Fetched
				if err != nil {
					r.sources[i].Status = Failed
				}
				for p, n := range added {
					r.counts[p].Total += n
				}
			})
		}
	}
	group.Wait()

	proxies := make([]*proxy.Proxy, 0, len(unique))
	for key := range unique {
		proxies = append(proxies, &proxy.Proxy{Key: key})
	}
	return proxies
}

func (r *Run) check(ctx context.Context, proxies []*proxy.Proxy) error {
	if len(proxies) == 0 || ctx.Err() != nil {
		return nil
	}
	c := r.opts.Config

	checker, err := proxy.NewChecker(r.opts.CheckURL)
	if err != nil {
		return err
	}
	checker.Timeout = c.Checking.Timeout.Duration()
	checker.ConnectTimeout = c.Checking.ConnectTimeout.Duration()
	checker.UserAgent = c.Checking.UserAgent
	checker.TLS = r.opts.CheckTLS
	checker.KeepBody = c.ExitIPEnabled()
	checker.Resolve(ctx)

	// The databases of this or an earlier run; a missing one leaves nulls.
	var readers [2]*maxminddb.Reader
	for _, db := range []DB{ASNDB, GeoDB} {
		if !r.databases[db].Enabled {
			continue
		}
		path, err := r.databasePath(db)
		if err == nil {
			readers[db], err = maxminddb.Open(path)
		}
		if err != nil {
			r.log.Warnf("%s data will be missing from the output: %v", db.Name(), err)
			continue
		}
		defer readers[db].Close()
	}

	workers := min(limitWorkers(c.Checking.MaxConcurrentChecks, r.log), len(proxies))
	// Lists group neighbours together; shuffling spreads the load.
	rand.Shuffle(len(proxies), func(i, j int) { proxies[i], proxies[j] = proxies[j], proxies[i] })

	r.setStage(Checking)
	r.log.Infof("Started checking %s %s", Grouped(len(proxies)), Plural(len(proxies), "proxy", "proxies"))

	queue := make(chan *proxy.Proxy)
	var group sync.WaitGroup
	for range workers {
		group.Go(func() {
			for p := range queue {
				err := checker.Check(ctx, p)
				if err != nil {
					// A check cut off by a stop says nothing about the proxy.
					if ctx.Err() != nil {
						continue
					}
					if r.log.DebugEnabled() {
						r.log.Debugf("%s: %v", p.Text(true), err)
					}
					r.mu.Lock()
					r.counts[p.Protocol].Checked++
					r.mu.Unlock()
					continue
				}
				p.ASN = lookup(readers[ASNDB], p.ExitIP, r.log)
				p.Geo = lookup(readers[GeoDB], p.ExitIP, r.log)
				englishNames(p.Geo)
				r.addWorking(p)
			}
		})
	}

	finished := make(chan struct{})
	if r.opts.LogProgress {
		go r.logProgress(finished)
	}

feed:
	for _, p := range proxies {
		select {
		case <-ctx.Done():
			break feed
		case queue <- p:
		}
	}
	close(queue)
	group.Wait()
	close(finished)
	return nil
}

func (r *Run) addWorking(p *proxy.Proxy) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counts[p.Protocol].Checked++
	r.counts[p.Protocol].Working++
	r.working = append(r.working, p)
	r.latencySum += p.Latency
	if r.minLatency == 0 || p.Latency < r.minLatency {
		r.minLatency = p.Latency
	}
	r.maxLatency = max(r.maxLatency, p.Latency)

	place, _ := slices.BinarySearchFunc(r.fastest, p, compareSpeed)
	if place < TopKept {
		r.fastest = slices.Insert(r.fastest, place, p)
		r.fastest = r.fastest[:min(len(r.fastest), TopKept)]
	}
}

func (r *Run) logProgress(finished <-chan struct{}) {
	ticker := time.NewTicker(progressInterval)
	defer ticker.Stop()
	start := time.Now()
	for {
		select {
		case <-finished:
			return
		case <-ticker.C:
			total := r.Snapshot().Total
			var line strings.Builder
			fmt.Fprintf(&line, "Checked %s of %s %s, %s working",
				Grouped(total.Checked), Grouped(total.Total),
				Plural(total.Total, "proxy", "proxies"), Grouped(total.Working))
			if total.Checked > 0 {
				left := (total.Total - total.Checked) * int(time.Since(start).Seconds()) / total.Checked
				line.WriteString(", about " + Clock(left) + " left")
			}
			r.log.Infof("%s", line.String())
		}
	}
}
