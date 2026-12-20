package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/westridaz/unifi-dashboard/internal/collector"
	"github.com/westridaz/unifi-dashboard/internal/config"
	"github.com/westridaz/unifi-dashboard/internal/notify"
	"github.com/westridaz/unifi-dashboard/internal/server"
	"github.com/westridaz/unifi-dashboard/internal/version"
	"github.com/westridaz/unifi-dashboard/web"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		healthcheck()
		return
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	log.Printf("unifi-dashboard %s · console %s · site %s · mode %s · poll %s", version.Version, cfg.Host, cfg.Site, cfg.Mode(), cfg.PollInterval)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var checker *version.Checker
	if cfg.UpdateCheck {
		checker = version.NewChecker(cfg.UpdateRepo)
		go checker.Run(ctx)
	}

	senders, problems := notify.FromConfig(cfg.Notify)
	for _, p := range problems {
		log.Printf("notify: %v", p)
	}
	notifier := notify.New(senders, cfg.Notify.Events)
	if ch := notifier.Channels(); len(ch) > 0 {
		log.Printf("notify: sending to %v (events: %v, grace %s)", ch, orAll(cfg.Notify.Events), cfg.Notify.Grace)
	}

	col := collector.New(cfg)
	col.SetVersion(checker.Info)
	col.SetNotifier(notifier)
	done := make(chan struct{})
	go func() { col.Run(ctx); close(done) }()

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           server.New(cfg, col, notifier, web.FS()),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	log.Printf("listening on %s", cfg.Listen)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-done
}

func orAll(v []string) any {
	if len(v) == 0 {
		return "all"
	}
	return v
}

// healthcheck lets the distroless image check itself without curl.
func healthcheck() {
	addr := os.Getenv("LISTEN")
	if addr == "" {
		addr = ":8080"
	}
	if addr[0] == ':' {
		addr = "127.0.0.1" + addr
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		os.Exit(1)
	}
}
