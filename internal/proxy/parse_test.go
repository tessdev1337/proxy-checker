package proxy

import (
	"slices"
	"strconv"
	"testing"
)

func endpoints(text string) []string {
	var found []string
	Matches([]byte(text), func(m Match) bool {
		found = append(found, m.HostCIDR+":"+strconv.Itoa(int(m.Port)))
		return true
	})
	return found
}

func TestMatches(t *testing.T) {
	for text, want := range map[string][]string{
		"1.2.3.4:8080":                            {"1.2.3.4:8080"},
		"proxy = 1.2.3.4:8080 (elite)":            {"1.2.3.4:8080"},
		"1.2.3.4:8080,5.6.7.8:1080,9.1.1.2:3128":  {"1.2.3.4:8080", "5.6.7.8:1080", "9.1.1.2:3128"},
		"1.2.3.4:8080 5.6.7.8:1080":               {"1.2.3.4:8080", "5.6.7.8:1080"},
		"1.2.3.4:80:5.6.7.8:81":                   {"1.2.3.4:80", "5.6.7.8:81"},
		"<td>1.2.3.4</td><td>1.2.3.4:8080</td>":   {"1.2.3.4:8080"},
		`{"proxy": "socks5://1.2.3.4:1080"}`:      {"1.2.3.4:1080"},
		"proxy.example.com:3128":                  {"proxy.example.com:3128"},
		"my-proxy.example.com:80 1proxy.ex.com:8": {"my-proxy.example.com:80", "1proxy.ex.com:8"},
		"localhost:8080":                          {"localhost:8080"},
		"1.2.3.0/24:8080":                         {"1.2.3.0/24:8080"},
		"1.2.3.4:65535\r\n":                       {"1.2.3.4:65535"},
		"x_1.2.3.4:80_y":                          {"1.2.3.4:80"},
		"sha256:1234":                             nil,
		"user1:12345":                             nil,
		"2024-01-15T12:34:56Z":                    nil,
		"1.2.3.256:8080":                          nil,
		"1.2.3.4:65536":                           nil,
		"1.2.3.4":                                 nil,
		"1.2.3.0/8:8080":                          nil,
		"updated 2024-01-15 12:30":                nil,
		"bumped to 2.5.0:8080":                    nil,
	} {
		if got := endpoints(text); !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

func TestMatchParts(t *testing.T) {
	var matches []Match
	Matches([]byte("socks5://user:pass@1.2.3.4:1080 SOCKS4A://2.2.2.2:80 4.4.4.4:80"),
		func(m Match) bool { matches = append(matches, m); return true })
	if len(matches) != 3 {
		t.Fatalf("got %+v", matches)
	}
	first := matches[0]
	if first.Scheme != "socks5" || first.Username != "user" || first.Password != "pass" ||
		!first.HasAuth || first.Host != "1.2.3.4" || first.Port != 1080 {
		t.Errorf("credentials: %+v", first)
	}
	if matches[1].Scheme != "SOCKS4A" || matches[2].Scheme != "" {
		t.Errorf("schemes: %+v", matches[1:])
	}
}

func TestParseExitIP(t *testing.T) {
	for body, want := range map[string]string{
		"1.2.3.4\n":                      "1.2.3.4",
		"\xef\xbb\xbf1.2.3.4\n":          "1.2.3.4",
		"  1.2.3.4:8080 ":                "1.2.3.4",
		`{"origin": "1.2.3.4"}`:          "1.2.3.4",
		`{"origin": "9.9.9.9, 1.2.3.4"}`: "1.2.3.4",
		`{"ip": "1.2.3.4"}`:              "",
		"<html>hello</html>":             "",
		"2001:db8::1":                    "",
		"1.2.3.4:notaport":               "",
		"":                               "",
	} {
		addr, ok := ParseExitIP([]byte(body))
		got := ""
		if ok {
			got = addr.String()
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", body, got, want)
		}
	}
}
