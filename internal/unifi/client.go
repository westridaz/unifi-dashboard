// Package unifi talks to a UniFi OS console (UDM, UDM SE, UDR, UCG …).
//
// Two APIs are used:
//   - the official Integration API (/proxy/network/integration/v1), with an API key;
//   - the older controller API (/proxy/network/api/s/<site>), with a local user's session.
//
// Everything here only reads. The local user can and should be read-only.
package unifi

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"sync"
	"time"
)

var ErrUnauthorized = errors.New("unauthorized")

type Client struct {
	host   string
	site   string
	apiKey string
	user   string
	pass   string
	hc     *http.Client

	mu        sync.Mutex
	csrf      string
	loggedIn  bool
	nextLogin time.Time // no login attempts before this (after a failure)
	failures  int
	lastErr   error
}

func New(host, site, apiKey, user, pass string, verifyTLS bool) *Client {
	jar, _ := cookiejar.New(nil)
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: !verifyTLS} //nolint:gosec // consoles ship self-signed certs; opt in with UNIFI_VERIFY_TLS=true
	return &Client{
		host: host, site: site, apiKey: apiKey, user: user, pass: pass,
		hc: &http.Client{Jar: jar, Transport: tr, Timeout: 20 * time.Second},
	}
}

func (c *Client) HasKey() bool  { return c.apiKey != "" }
func (c *Client) HasUser() bool { return c.user != "" }

// ---------- legacy controller API (session) ----------

// login signs in, but backs off after failures: UniFi OS locks an account
// for a while after repeated failed logins, and retrying every poll keeps
// that lock in place.
func (c *Client) login(ctx context.Context) error {
	if time.Now().Before(c.nextLogin) {
		return fmt.Errorf("%w; next try at %s", c.lastErr, c.nextLogin.Format("15:04"))
	}
	err := c.doLogin(ctx)
	if err == nil {
		c.failures, c.lastErr = 0, nil
		return nil
	}
	c.failures++
	wait := time.Duration(1<<min(c.failures-1, 4)) * time.Minute // 1, 2, 4, 8, 16 min
	if errors.Is(err, errRateLimited) && wait < 10*time.Minute {
		wait = 10 * time.Minute
	}
	c.lastErr, c.nextLogin = err, time.Now().Add(wait)
	return fmt.Errorf("%w; next try at %s", err, c.nextLogin.Format("15:04"))
}

var errRateLimited = errors.New("login: rate-limited by the console (too many failed logins)")

func (c *Client) doLogin(ctx context.Context) error {
	body, _ := json.Marshal(map[string]any{"username": c.user, "password": c.pass, "rememberMe": true})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, c.host+"/api/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("login: %w", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("login: wrong username or password, or two-factor is on for this account (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return errRateLimited
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("login: HTTP %d", resp.StatusCode)
	}
	c.csrf = firstNonEmpty(resp.Header.Get("X-Updated-Csrf-Token"), resp.Header.Get("X-Csrf-Token"))
	c.loggedIn = true
	return nil
}

// Legacy calls /proxy/network/api/s/<site>/<path>. body nil → GET, else POST.
// It returns the "data" array of the response.
func (c *Client) Legacy(ctx context.Context, path string, body any) ([]map[string]any, error) {
	raw, err := c.session(ctx, "/proxy/network/api/s/"+c.site+"/"+strings.TrimLeft(path, "/"), body)
	if err != nil {
		return nil, err
	}
	var env struct {
		Meta struct {
			RC  string `json:"rc"`
			Msg string `json:"msg"`
		} `json:"meta"`
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if env.Meta.RC != "" && env.Meta.RC != "ok" {
		return nil, fmt.Errorf("%s: %s", path, env.Meta.Msg)
	}
	return env.Data, nil
}

// V2 calls /proxy/network/v2/api/site/<site>/<path> and returns the raw body.
func (c *Client) V2(ctx context.Context, path string, body any) ([]byte, error) {
	return c.session(ctx, "/proxy/network/v2/api/site/"+c.site+"/"+strings.TrimLeft(path, "/"), body)
}

func (c *Client) session(ctx context.Context, path string, body any) ([]byte, error) {
	if c.user == "" {
		return nil, errors.New("no local user configured")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for attempt := 0; attempt < 2; attempt++ {
		if !c.loggedIn {
			if err := c.login(ctx); err != nil {
				return nil, err
			}
		}
		raw, status, err := c.doSession(ctx, path, body)
		if err != nil {
			return nil, err
		}
		if status == http.StatusUnauthorized {
			c.loggedIn = false
			continue
		}
		if status >= 300 {
			return nil, fmt.Errorf("%s: HTTP %d", path, status)
		}
		return raw, nil
	}
	return nil, ErrUnauthorized
}

func (c *Client) doSession(ctx context.Context, path string, body any) ([]byte, int, error) {
	method := http.MethodGet
	var rdr io.Reader
	if body != nil {
		method = http.MethodPost
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequestWithContext(ctx, method, c.host+path, rdr)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.csrf != "" {
		req.Header.Set("X-Csrf-Token", c.csrf)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if t := resp.Header.Get("X-Updated-Csrf-Token"); t != "" {
		c.csrf = t
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	return raw, resp.StatusCode, err
}

// ---------- official Integration API (API key) ----------

// Integration calls /proxy/network/integration/v1/<path> and decodes into out.
func (c *Client) Integration(ctx context.Context, path string, out any) error {
	if c.apiKey == "" {
		return errors.New("no API key configured")
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.host+"/proxy/network/integration/v1/"+strings.TrimLeft(path, "/"), nil)
	req.Header.Set("X-API-Key", c.apiKey)
	req.Header.Set("Accept", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("API key refused (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Page is the Integration API's list envelope.
type Page[T any] struct {
	Offset     int `json:"offset"`
	Limit      int `json:"limit"`
	Count      int `json:"count"`
	TotalCount int `json:"totalCount"`
	Data       []T `json:"data"`
}

// All fetches every page of a list endpoint.
func All[T any](ctx context.Context, c *Client, path string) ([]T, error) {
	var out []T
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	for offset := 0; ; {
		var p Page[T]
		if err := c.Integration(ctx, fmt.Sprintf("%s%soffset=%d&limit=200", path, sep, offset), &p); err != nil {
			return out, err
		}
		out = append(out, p.Data...)
		offset += len(p.Data)
		if len(p.Data) == 0 || offset >= p.TotalCount {
			return out, nil
		}
	}
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
