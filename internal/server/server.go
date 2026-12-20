// Package server serves the UI and the snapshot API.
package server

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/westridaz/unifi-dashboard/internal/collector"
	"github.com/westridaz/unifi-dashboard/internal/config"
	"github.com/westridaz/unifi-dashboard/internal/notify"
)

func New(cfg config.Config, col *collector.Collector, n *notify.Notifier, static fs.FS) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	})

	mux.HandleFunc("GET /api/snapshot", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(col.JSON())
	})

	// Server-sent events: one message per poll.
	mux.HandleFunc("GET /api/stream", func(w http.ResponseWriter, r *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Accel-Buffering", "no") // Nginx Proxy Manager: don't buffer
		ch, unsub := col.Subscribe()
		defer unsub()
		fmt.Fprintf(w, "data: %s\n\n", col.JSON())
		fl.Flush()
		ping := time.NewTicker(25 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case b := <-ch:
				fmt.Fprintf(w, "data: %s\n\n", b)
				fl.Flush()
			case <-ping.C:
				fmt.Fprint(w, ": ping\n\n")
				fl.Flush()
			}
		}
	})

	// Notifications: which channels, what was sent, and a test.
	mux.HandleFunc("GET /api/notify", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(map[string]any{"channels": n.Channels(), "events": cfg.Notify.Events, "grace": human(cfg.Notify.Grace), "sent": n.Log()})
	})
	mux.HandleFunc("POST /api/notify/test", func(w http.ResponseWriter, r *http.Request) {
		// Same-origin only: a page elsewhere can't make the dashboard send.
		if o := r.Header.Get("Origin"); o != "" && !strings.HasSuffix(o, "://"+r.Host) {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := n.Test(cfg.Notify.PublicURL); err != nil {
			w.WriteHeader(http.StatusTooManyRequests)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"sent": n.Channels()})
	})

	// One client's last 24 h and the system-log lines about it.
	mux.HandleFunc("GET /api/client/{mac}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(col.Client(r.PathValue("mac")))
	})
	// The LTE backup: failover periods and signal (days=1..30).
	mux.HandleFunc("GET /api/lte", func(w http.ResponseWriter, r *http.Request) {
		days, _ := strconv.Atoi(r.URL.Query().Get("days"))
		if days < 1 || days > 30 {
			days = 7
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(col.LTE(days))
	})

	// Prometheus
	if cfg.Metrics {
		mux.HandleFunc("GET /metrics", metrics(col, cfg.MetricsClients))
	}

	// Chart data: /api/history?range=1h|24h|7d|30d
	mux.HandleFunc("GET /api/history", func(w http.ResponseWriter, r *http.Request) {
		ranges := map[string]time.Duration{"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}
		rng := r.URL.Query().Get("range")
		d, ok := ranges[rng]
		if !ok {
			rng, d = "24h", 24*time.Hour
		}
		to := time.Now()
		from := to.Add(-d)
		step, pts := col.History(from, to, 360)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(map[string]any{"range": rng, "from": from.Unix(), "to": to.Unix(), "step": step, "points": pts})
	})

	// Which console endpoints work on this firmware: status and field names only.
	mux.HandleFunc("GET /api/debug/probe", func(w http.ResponseWriter, r *http.Request) {
		if !cfg.Debug {
			http.Error(w, "set DEBUG=true to use the probe", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(col.Probe(r.Context()))
	})

	// Files are built into the binary without dates, so tell browsers to
	// check back every time; otherwise an update can keep showing old script.
	files := http.FileServerFS(static)
	mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/fonts/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}))

	var h http.Handler = mux
	h = securityHeaders(h)
	if cfg.DashUser != "" {
		h = basicAuth(cfg.DashUser, cfg.DashPass, h)
	}
	return h
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data:")
		next.ServeHTTP(w, r)
	})
}

func basicAuth(user, pass string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		u, p, ok := r.BasicAuth()
		if !ok || subtle.ConstantTimeCompare([]byte(u), []byte(user)) != 1 || subtle.ConstantTimeCompare([]byte(p), []byte(pass)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="UniFi dashboard"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func human(d time.Duration) string {
	switch {
	case d%time.Hour == 0 && d >= time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + " h"
	case d%time.Minute == 0 && d >= time.Minute:
		return strconv.Itoa(int(d/time.Minute)) + " min"
	}
	return strconv.Itoa(int(d/time.Second)) + " s"
}
