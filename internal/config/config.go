// Package config reads config.toml.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"cutekit-proxy/internal/proxy"
)

// CheckURL is the only page proxies are tested against.
const CheckURL = "https://httpbin.org/ip"

// EnvPath names the environment variable that points to another config file.
const EnvPath = "CUTEKIT_PROXY_CONFIG"

const browserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36"

// Config is the whole config file.
type Config struct {
	Debug    bool     `toml:"debug"`
	Output   Output   `toml:"output"`
	Checking Checking `toml:"checking"`
	Scraping Scraping `toml:"scraping"`
}

// Output says what is written, and where.
type Output struct {
	Path        string     `toml:"path"`
	SortBySpeed bool       `toml:"sort_by_speed"`
	TXT         TXTOutput  `toml:"txt"`
	JSON        JSONOutput `toml:"json"`
}

// TXTOutput controls the plain text lists.
type TXTOutput struct {
	Enabled bool `toml:"enabled"`
}

// JSONOutput controls the JSON files and the data added to them.
type JSONOutput struct {
	Enabled            bool `toml:"enabled"`
	IncludeASN         bool `toml:"include_asn"`
	IncludeGeolocation bool `toml:"include_geolocation"`
}

// Checking controls how proxies are tested.
type Checking struct {
	MaxConcurrentChecks int     `toml:"max_concurrent_checks"`
	Timeout             Seconds `toml:"timeout"`
	ConnectTimeout      Seconds `toml:"connect_timeout"`
	UserAgent           string  `toml:"user_agent"`
}

// Scraping controls where proxies come from.
type Scraping struct {
	MaxProxiesPerSource int     `toml:"max_proxies_per_source"`
	Timeout             Seconds `toml:"timeout"`
	ConnectTimeout      Seconds `toml:"connect_timeout"`
	Proxy               string  `toml:"proxy"`
	UserAgent           string  `toml:"user_agent"`
	HTTP                Group   `toml:"http"`
	SOCKS4              Group   `toml:"socks4"`
	SOCKS5              Group   `toml:"socks5"`
}

// Group is the sources of one protocol.
type Group struct {
	Enabled bool     `toml:"enabled"`
	URLs    []Source `toml:"urls"`
}

// Source is a URL or a local file with a proxy list.
type Source struct {
	URL       string
	BasicAuth *BasicAuth
	Headers   map[string]string
}

// BasicAuth is the login of a source.
type BasicAuth struct {
	Username string
	Password string
}

// UnmarshalTOML accepts both "url" and { url = ..., basic_auth = ..., headers = ... }.
func (s *Source) UnmarshalTOML(value any) error {
	switch v := value.(type) {
	case string:
		*s = Source{URL: v}
		return nil
	case map[string]any:
		*s = Source{}
		for key, entry := range v {
			switch key {
			case "url":
				text, ok := entry.(string)
				if !ok {
					return errors.New("source url must be a string")
				}
				s.URL = text
			case "basic_auth":
				fields, err := stringTable(entry, "basic_auth", "username", "password")
				if err != nil {
					return err
				}
				if _, ok := fields["username"]; !ok {
					return errors.New("basic_auth needs a username")
				}
				s.BasicAuth = &BasicAuth{Username: fields["username"], Password: fields["password"]}
			case "headers":
				headers, err := stringTable(entry, "headers")
				if err != nil {
					return err
				}
				s.Headers = headers
			default:
				return fmt.Errorf("unknown source option %q", key)
			}
		}
		if s.URL == "" {
			return errors.New("a source needs a url")
		}
		return nil
	default:
		return errors.New("a source must be a string or a table")
	}
}

// stringTable checks that value is a table of strings with only the allowed keys.
func stringTable(value any, name string, allowed ...string) (map[string]string, error) {
	table, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s must be a table", name)
	}
	result := make(map[string]string, len(table))
	for key, entry := range table {
		if len(allowed) > 0 && !slices.Contains(allowed, key) {
			return nil, fmt.Errorf("unknown %s option %q", name, key)
		}
		text, ok := entry.(string)
		if !ok {
			return nil, fmt.Errorf("%s.%s must be a string", name, key)
		}
		result[key] = text
	}
	return result, nil
}

// Seconds is a duration written as a number of seconds.
type Seconds time.Duration

// UnmarshalTOML accepts whole and fractional seconds.
func (s *Seconds) UnmarshalTOML(value any) error {
	var seconds float64
	switch v := value.(type) {
	case int64:
		seconds = float64(v)
	case float64:
		seconds = v
	default:
		return errors.New("timeout must be a number of seconds")
	}
	if !(seconds > 0) || seconds > 1e9 {
		return errors.New("timeout must be positive")
	}
	*s = Seconds(seconds * float64(time.Second))
	return nil
}

// Duration converts to time.Duration.
func (s Seconds) Duration() time.Duration { return time.Duration(s) }

// Default returns the settings used for anything the file leaves out.
func Default() *Config {
	return &Config{
		Output: Output{
			Path:        "./out",
			SortBySpeed: true,
			TXT:         TXTOutput{Enabled: true},
			JSON:        JSONOutput{Enabled: true, IncludeASN: true, IncludeGeolocation: true},
		},
		Checking: Checking{
			MaxConcurrentChecks: 512,
			Timeout:             Seconds(10 * time.Second),
			ConnectTimeout:      Seconds(5 * time.Second),
			UserAgent:           browserUserAgent,
		},
		Scraping: Scraping{
			MaxProxiesPerSource: 100_000,
			Timeout:             Seconds(10 * time.Second),
			ConnectTimeout:      Seconds(5 * time.Second),
			UserAgent:           browserUserAgent,
			HTTP:                Group{Enabled: true},
			SOCKS4:              Group{Enabled: true},
			SOCKS5:              Group{Enabled: true},
		},
	}
}

// Path returns the config file to read.
func Path() string {
	if path := os.Getenv(EnvPath); path != "" {
		return path
	}
	return "config.toml"
}

// Load reads and validates a config file. The warnings name unknown options.
func Load(path string) (*Config, []string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read config: %w", err)
	}
	return Parse(string(data))
}

// Parse is Load for text already in memory.
func Parse(text string) (*Config, []string, error) {
	c := Default()
	meta, err := toml.Decode(text, c)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse TOML config: %w", err)
	}
	var warnings []string
	for _, key := range meta.Undecoded() {
		// Source tables are decoded (and verified) by Source itself.
		if name := key.String(); !strings.Contains(name, ".urls") {
			warnings = append(warnings, "unknown config option: "+name)
		}
	}
	return c, warnings, c.validate()
}

func (c *Config) validate() error {
	if !c.Output.TXT.Enabled && !c.Output.JSON.Enabled {
		return errors.New("at least one of 'output.json' or 'output.txt' must be enabled")
	}
	if c.Output.Path == "" {
		return errors.New("output.path must not be empty")
	}
	if c.Checking.MaxConcurrentChecks < 1 {
		return errors.New("checking.max_concurrent_checks must be at least 1")
	}
	if c.Scraping.MaxProxiesPerSource < 0 {
		return errors.New("scraping.max_proxies_per_source must not be negative")
	}
	for name, agent := range map[string]string{
		"checking.user_agent": c.Checking.UserAgent,
		"scraping.user_agent": c.Scraping.UserAgent,
	} {
		if strings.ContainsAny(agent, "\r\n\x00") {
			return fmt.Errorf("invalid %s", name)
		}
	}
	if raw := strings.TrimSpace(c.Scraping.Proxy); raw != "" {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || !slices.Contains(
			[]string{"http", "https", "socks4", "socks4a", "socks5", "socks5h"}, u.Scheme) {
			return fmt.Errorf("scraping.proxy %q is not a valid http, https, socks4 or socks5 url", raw)
		}
	}
	return nil
}

// Group returns the sources of a protocol.
func (c *Config) Group(p proxy.Protocol) Group {
	switch p {
	case proxy.SOCKS4:
		return c.Scraping.SOCKS4
	case proxy.SOCKS5:
		return c.Scraping.SOCKS5
	default:
		return c.Scraping.HTTP
	}
}

// Enabled reports whether proxies of this protocol are wanted.
func (c *Config) Enabled(p proxy.Protocol) bool { return c.Group(p).Enabled }

// ExitIPEnabled reports whether exit addresses are recorded.
func (c *Config) ExitIPEnabled() bool { return c.Output.JSON.Enabled }

// ASNEnabled reports whether the ASN database is needed.
func (c *Config) ASNEnabled() bool { return c.ExitIPEnabled() && c.Output.JSON.IncludeASN }

// GeoEnabled reports whether the geolocation database is needed.
func (c *Config) GeoEnabled() bool { return c.ExitIPEnabled() && c.Output.JSON.IncludeGeolocation }
