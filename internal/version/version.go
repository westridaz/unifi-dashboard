// Package version knows which build is running and whether a newer
// release exists on GitHub.
package version

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Version is set at build time: -ldflags "-X .../internal/version.Version=v0.1.0".
var Version = "dev"

type Checker struct {
	repo string // owner/name
	hc   *http.Client

	mu     sync.RWMutex
	latest string
	url    string
}

func NewChecker(repo string) *Checker {
	return &Checker{repo: repo, hc: &http.Client{Timeout: 15 * time.Second}}
}

// Run asks GitHub for the latest release now and every 6 hours.
func (c *Checker) Run(ctx context.Context) {
	if c == nil || c.repo == "" {
		return
	}
	t := time.NewTicker(6 * time.Hour)
	defer t.Stop()
	for {
		c.check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (c *Checker) check(ctx context.Context) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/"+c.repo+"/releases/latest", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var rel struct {
		Tag string `json:"tag_name"`
		URL string `json:"html_url"`
	}
	if json.NewDecoder(resp.Body).Decode(&rel) == nil && rel.Tag != "" {
		c.mu.Lock()
		c.latest, c.url = rel.Tag, rel.URL
		c.mu.Unlock()
	}
}

// Info is what the UI shows.
type Info struct {
	Current   string `json:"current"`
	Latest    string `json:"latest,omitempty"`
	URL       string `json:"url,omitempty"`
	Available bool   `json:"updateAvailable"`
}

func (c *Checker) Info() Info {
	i := Info{Current: Version}
	if c == nil {
		return i
	}
	c.mu.RLock()
	i.Latest, i.URL = c.latest, c.url
	c.mu.RUnlock()
	i.Available = i.Latest != "" && Newer(i.Latest, i.Current)
	return i
}

// Newer reports whether release a is newer than b. Builds that aren't a
// release (dev, main-…) never get a notice: they track main already.
func Newer(a, b string) bool {
	pa, ok1 := parse(a)
	pb, ok2 := parse(b)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func parse(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
