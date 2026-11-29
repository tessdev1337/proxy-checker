package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"
)

// A database download has no total time limit, however slow the connection;
// only a connection that delivers nothing for this long is given up on.
const stallTimeout = 60 * time.Second

// DB is one of the GeoLite databases.
type DB int

// The databases.
const (
	ASNDB DB = iota
	GeoDB
)

// Name is how the database is called in messages.
func (d DB) Name() string {
	if d == ASNDB {
		return "ASN"
	}
	return "geolocation"
}

func (d DB) fileName() string {
	if d == ASNDB {
		return "asn_database.mmdb"
	}
	return "geolocation_database.mmdb"
}

var databaseURLs = [2]string{
	ASNDB: "https://raw.githubusercontent.com/P3TERX/GeoLite.mmdb/refs/heads/download/GeoLite2-ASN.mmdb",
	GeoDB: "https://raw.githubusercontent.com/P3TERX/GeoLite.mmdb/refs/heads/download/GeoLite2-City.mmdb",
}

// DBState is the progress of one database.
type DBState struct {
	Enabled    bool
	Done       bool
	OK         bool
	Downloaded int64
	Total      int64
}

// DefaultCacheDir is where the databases are kept between runs.
func DefaultCacheDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("failed to get user's cache directory: %w", err)
	}
	return filepath.Join(base, "cutekit_proxy"), nil
}

type downloader struct {
	client    *http.Client // without a total timeout
	userAgent string
	url       string
	path      string
	log       *Logger
	mu        *sync.Mutex
	state     *DBState
}

func canOpen(path string) bool {
	reader, err := maxminddb.Open(path)
	if err != nil {
		return false
	}
	reader.Close()
	return true
}

func (d *downloader) run(ctx context.Context, db DB) error {
	if err := os.MkdirAll(filepath.Dir(d.path), 0o755); err != nil {
		return err
	}
	temp, etagPath := d.path+".tmp", d.path+".etag"
	os.Remove(temp) // left by a download that was cut short

	request, err := http.NewRequest(http.MethodGet, d.url, nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", d.userAgent)
	// The ETag only vouches for a file that still opens.
	if canOpen(d.path) {
		if etag, err := os.ReadFile(etagPath); err == nil {
			request.Header.Set("If-None-Match", string(etag))
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stall := time.AfterFunc(stallTimeout, cancel)
	defer stall.Stop()

	response, err := get(ctx, d.client, request)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	switch response.StatusCode {
	case http.StatusNotModified:
		d.log.Infof("Latest %s database is already cached at %s", db.Name(), d.path)
		return nil
	case http.StatusOK:
	default:
		return fmt.Errorf("HTTP status %s", response.Status)
	}

	d.mu.Lock()
	d.state.Total = max(0, response.ContentLength)
	d.mu.Unlock()

	file, err := os.Create(temp)
	if err != nil {
		return err
	}
	defer os.Remove(temp)

	buffer := make([]byte, 64*1024)
	for {
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			stall.Reset(stallTimeout)
			if _, err := file.Write(buffer[:n]); err != nil {
				file.Close()
				return err
			}
			d.mu.Lock()
			d.state.Downloaded += int64(n)
			d.mu.Unlock()
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			file.Close()
			return readErr
		}
	}
	if err := file.Close(); err != nil {
		return err
	}

	// A body that isn't a database must not replace one that works.
	if !canOpen(temp) {
		return errors.New("the downloaded file is not a valid database")
	}
	if err := os.Rename(temp, d.path); err != nil {
		return err
	}
	d.log.Infof("Downloaded %s database to %s", db.Name(), d.path)

	if etag := response.Header.Get("ETag"); etag != "" {
		err = os.WriteFile(etagPath, []byte(etag), 0o644)
	} else if err = os.Remove(etagPath); errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		d.log.Warnf("%s database will be downloaded again next run: %v", db.Name(), err)
	}
	return nil
}

// lookup returns the record of an address, or nil.
func lookup(reader *maxminddb.Reader, addr netip.Addr, log *Logger) map[string]any {
	if reader == nil || !addr.IsValid() {
		return nil
	}
	result := reader.Lookup(addr)
	if !result.Found() {
		return nil
	}
	var record map[string]any
	if err := result.Decode(&record); err != nil {
		// A bad record costs one proxy its data, not the whole run.
		log.Warnf("failed to look up %s in IP database: %v", addr, err)
		return nil
	}
	return record
}

// englishNames drops the translations from every "names" table.
func englishNames(value any) {
	switch v := value.(type) {
	case map[string]any:
		for key, entry := range v {
			if names, ok := entry.(map[string]any); ok && key == "names" {
				english, found := names["en"]
				clear(names)
				if found {
					names["en"] = english
				}
				continue
			}
			englishNames(entry)
		}
	case []any:
		for _, entry := range v {
			englishNames(entry)
		}
	}
}
