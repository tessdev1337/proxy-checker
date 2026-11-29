package engine

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"cutekit-proxy/internal/config"
	"cutekit-proxy/internal/proxy"
)

// record is one entry of proxies.json.
type record struct {
	Protocol    proxy.Protocol `json:"protocol"`
	Username    *string        `json:"username"`
	Password    *string        `json:"password"`
	Host        string         `json:"host"`
	Port        uint16         `json:"port"`
	Timeout     *float64       `json:"timeout"`
	ExitIP      *netip.Addr    `json:"exit_ip"`
	ASN         map[string]any `json:"asn"`
	Geolocation map[string]any `json:"geolocation"`
}

func toRecord(p *proxy.Proxy) record {
	r := record{Protocol: p.Protocol, Host: p.Host, Port: p.Port, ASN: p.ASN, Geolocation: p.Geo}
	if p.HasAuth {
		r.Username, r.Password = &p.Username, &p.Password
	}
	if p.Latency > 0 {
		seconds := math.Round(p.Latency.Seconds()*100) / 100
		r.Timeout = &seconds
	}
	if p.ExitIP.IsValid() {
		r.ExitIP = &p.ExitIP
	}
	return r
}

func compareIdentity(a, b *proxy.Proxy) int {
	return cmp.Or(
		cmp.Compare(boolRank(a.HasAuth), boolRank(b.HasAuth)),
		cmp.Compare(a.Username, b.Username),
		cmp.Compare(a.Password, b.Password),
	)
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// compareSpeed puts the fastest first and unchecked proxies last.
func compareSpeed(a, b *proxy.Proxy) int {
	latency := func(p *proxy.Proxy) time.Duration {
		if p.Latency == 0 {
			return math.MaxInt64
		}
		return p.Latency
	}
	return cmp.Or(
		cmp.Compare(latency(a), latency(b)),
		cmp.Compare(a.Protocol, b.Protocol),
		cmp.Compare(a.Host, b.Host),
		cmp.Compare(a.Port, b.Port),
		compareIdentity(a, b),
	)
}

// compareNatural orders by protocol, address and port, so it is stable between runs.
func compareNatural(a, b *proxy.Proxy) int {
	host := func(x, y string) int {
		xip, xerr := netip.ParseAddr(x)
		yip, yerr := netip.ParseAddr(y)
		xv4, yv4 := xerr == nil && xip.Is4(), yerr == nil && yip.Is4()
		switch {
		case xv4 && yv4:
			return xip.Compare(yip)
		case xv4:
			return -1
		case yv4:
			return 1
		}
		return strings.Compare(x, y)
	}
	return cmp.Or(
		cmp.Compare(a.Protocol, b.Protocol),
		host(a.Host, b.Host),
		cmp.Compare(a.Port, b.Port),
		compareIdentity(a, b),
	)
}

func encodeJSON(proxies []*proxy.Proxy, pretty bool) ([]byte, error) {
	records := make([]record, len(proxies))
	for i, p := range proxies {
		records[i] = toRecord(p)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if pretty {
		encoder.SetIndent("", "  ")
	}
	if err := encoder.Encode(records); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

func textList(proxies []*proxy.Proxy, includeProtocol bool, keep func(*proxy.Proxy) bool) []byte {
	var lines []string
	for _, p := range proxies {
		if keep == nil || keep(p) {
			lines = append(lines, p.Text(includeProtocol))
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

// commitFile moves a finished temporary file over the real one.
func commitFile(from, to string) error {
	err := os.Rename(from, to)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	// Windows refuses to replace a file that a reader holds open, though it
	// usually allows overwriting it. That isn't atomic, so it is the fallback.
	source, err := os.Open(from)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.Create(to)
	if err != nil {
		return fmt.Errorf("failed to replace %s: %w", to, err)
	}
	if _, err := io.Copy(target, source); err != nil {
		target.Close()
		return err
	}
	if err := target.Close(); err != nil {
		return err
	}
	source.Close()
	return os.Remove(from)
}

// clearPrevious removes what it can; the rest is left for a later save.
func clearPrevious(previous string, log *Logger) {
	entries, err := os.ReadDir(previous)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(previous, entry.Name())); err != nil {
			log.Warnf("%v", err)
		}
	}
	os.Remove(previous)
}

// commitDirectory swaps a staged directory in. The previous one is moved aside
// first, so that a failure can put it back.
func commitDirectory(from, to string, log *Logger) error {
	previous := to + ".old"
	aside := ""
	if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		clearPrevious(previous, log)
		if err := os.MkdirAll(previous, 0o755); err != nil {
			return err
		}
		aside = filepath.Join(previous, strconv.FormatInt(time.Now().UnixNano(), 10))
		if err := os.Rename(to, aside); err != nil {
			clearPrevious(previous, log)
			return fmt.Errorf("failed to move %s aside: %w", to, err)
		}
	}
	if err := os.Rename(from, to); err != nil {
		if aside != "" {
			if restore := os.Rename(aside, to); restore != nil {
				return fmt.Errorf("%w; the previous output is in %s: %v", err, aside, restore)
			}
			clearPrevious(previous, log)
		}
		return err
	}
	clearPrevious(previous, log)
	return nil
}

// Save writes the proxies in every enabled format and returns where they went.
// The slice is sorted in place.
func Save(c *config.Config, proxies []*proxy.Proxy, log *Logger) (string, error) {
	if c.Output.SortBySpeed {
		slices.SortFunc(proxies, compareSpeed)
	} else {
		slices.SortFunc(proxies, compareNatural)
	}
	root := c.Output.Path
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("failed to create directory: %w", err)
	}

	// Everything is staged before anything is replaced.
	var files []string
	if c.Output.JSON.Enabled {
		for name, pretty := range map[string]bool{"proxies.json": false, "proxies_pretty.json": true} {
			data, err := encodeJSON(proxies, pretty)
			if err != nil {
				return "", err
			}
			path := filepath.Join(root, name)
			if err := os.WriteFile(path+".tmp", data, 0o644); err != nil {
				return "", fmt.Errorf("failed to write: %w", err)
			}
			files = append(files, path)
		}
	}

	directory := filepath.Join(root, "proxies")
	staging := directory + ".tmp"
	if c.Output.TXT.Enabled {
		if err := os.RemoveAll(staging); err != nil {
			return "", err
		}
		if err := os.MkdirAll(staging, 0o755); err != nil {
			return "", err
		}
		lists := map[string][]byte{"all.txt": textList(proxies, true, nil)}
		for _, protocol := range proxy.Protocols {
			if c.Enabled(protocol) {
				lists[protocol.String()+".txt"] = textList(proxies, false,
					func(p *proxy.Proxy) bool { return p.Protocol == protocol })
			}
		}
		for name, data := range lists {
			if err := os.WriteFile(filepath.Join(staging, name), data, 0o644); err != nil {
				return "", fmt.Errorf("failed to write: %w", err)
			}
		}
	}

	// A file held open somewhere must not cost the formats that can be saved.
	var failures []error
	for _, path := range files {
		failures = append(failures, commitFile(path+".tmp", path))
	}
	if c.Output.TXT.Enabled {
		failures = append(failures, commitDirectory(staging, directory, log))
	}
	if err := errors.Join(failures...); err != nil {
		return "", err
	}

	if absolute, err := filepath.Abs(root); err == nil {
		return absolute, nil
	}
	return root, nil
}

// LoadSaved reads the proxies.json of an earlier run.
func LoadSaved(path string) ([]*proxy.Proxy, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var records []struct {
		Protocol    string         `json:"protocol"`
		Username    *string        `json:"username"`
		Password    *string        `json:"password"`
		Host        string         `json:"host"`
		Port        uint16         `json:"port"`
		Timeout     *float64       `json:"timeout"`
		ExitIP      *string        `json:"exit_ip"`
		ASN         map[string]any `json:"asn"`
		Geolocation map[string]any `json:"geolocation"`
	}
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, err
	}
	var written time.Time
	if info, err := os.Stat(path); err == nil {
		written = info.ModTime()
	}
	proxies := make([]*proxy.Proxy, 0, len(records))
	for _, r := range records {
		protocol, ok := proxy.ParseProtocol(r.Protocol)
		if !ok || r.Host == "" {
			continue
		}
		p := &proxy.Proxy{
			Key:       proxy.Key{Protocol: protocol, Host: r.Host, Port: r.Port},
			ASN:       r.ASN,
			Geo:       r.Geolocation,
			CheckedAt: written,
		}
		if r.Username != nil && r.Password != nil {
			p.Username, p.Password, p.HasAuth = *r.Username, *r.Password, true
		}
		if r.Timeout != nil {
			p.Latency = time.Duration(*r.Timeout * float64(time.Second))
		}
		if r.ExitIP != nil {
			p.ExitIP, _ = netip.ParseAddr(*r.ExitIP)
		}
		proxies = append(proxies, p)
	}
	return proxies, nil
}

// summary is the closing message of a run.
func summary(c *config.Config, found, saved [3]int, location string, stopped bool) string {
	var foundTotal, savedTotal int
	var breakdown []string
	for _, protocol := range proxy.Protocols {
		if c.Enabled(protocol) {
			foundTotal += found[protocol]
			savedTotal += saved[protocol]
			breakdown = append(breakdown, fmt.Sprintf("%s %s",
				strings.ToUpper(protocol.String()), Grouped(saved[protocol])))
		}
	}
	var text string
	if stopped {
		// Out of everything found, the rest would read as having failed.
		text = fmt.Sprintf("Saved %s %s found before the stop to %s",
			Grouped(savedTotal), Plural(savedTotal, "proxy", "proxies"), location)
	} else {
		text = fmt.Sprintf("Saved %s of %s %s to %s",
			Grouped(savedTotal), Grouped(foundTotal), Plural(foundTotal, "proxy", "proxies"), location)
	}
	if len(breakdown) > 1 {
		text += " (" + strings.Join(breakdown, ", ") + ")"
	}
	return text
}
