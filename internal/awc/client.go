package awc

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Cache file names under BaseURL.
const (
	MetarsFile   = "/data/cache/metars.cache.csv.gz"
	TAFsFile     = "/data/cache/tafs.cache.xml.gz"
	StationsFile = "/data/cache/stations.cache.json.gz"
)

// ErrNotModified means the file hasn't changed since the last fetch.
var ErrNotModified = errors.New("not modified")

// maxFileBytes caps a decompressed cache file (the METAR file is about 2 MB).
const maxFileBytes = 64 << 20

// Client downloads cache files, remembering each file's ETag and
// Last-Modified so unchanged files cost a 304 and no parsing.
type Client struct {
	BaseURL   string
	UserAgent string
	HTTP      *http.Client

	mu         sync.Mutex
	validators map[string]validator
}

type validator struct{ etag, lastModified string }

// NewClient returns a client for baseURL (normally https://aviationweather.gov).
func NewClient(baseURL, userAgent string, timeout time.Duration) *Client {
	return &Client{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		UserAgent:  userAgent,
		HTTP:       &http.Client{Timeout: timeout},
		validators: map[string]validator{},
	}
}

// Fetch downloads file and calls parse with its decompressed body. It returns
// ErrNotModified when the file hasn't changed since the last successful fetch.
// The validators are only remembered once parse succeeds, so a file that
// failed to parse is downloaded again next time.
func (c *Client) Fetch(ctx context.Context, file string, parse func(io.Reader) error) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+file, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	c.mu.Lock()
	v := c.validators[file]
	c.mu.Unlock()
	if v.etag != "" {
		req.Header.Set("If-None-Match", v.etag)
	}
	if v.lastModified != "" {
		req.Header.Set("If-Modified-Since", v.lastModified)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotModified:
		return ErrNotModified
	case resp.StatusCode != http.StatusOK:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%s: HTTP %d", file, resp.StatusCode)
	}

	var body io.Reader = resp.Body
	// The files are gzip archives (served as application/octet-stream, so
	// net/http doesn't decompress them itself).
	if strings.HasSuffix(file, ".gz") {
		zr, err := gzip.NewReader(resp.Body)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		defer zr.Close()
		body = zr
	}
	if err := parse(io.LimitReader(body, maxFileBytes)); err != nil {
		return err
	}
	c.mu.Lock()
	c.validators[file] = validator{etag: resp.Header.Get("ETag"), lastModified: resp.Header.Get("Last-Modified")}
	c.mu.Unlock()
	return nil
}
