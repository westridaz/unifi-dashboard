// Package config reads the dashboard's settings from environment variables.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Host      string // https://192.168.1.1
	Site      string // legacy site name, usually "default"
	APIKey    string // Integration API key (Network → Settings → Control Plane → Integrations)
	User      string // local read-only user (optional, unlocks DPI, events, IPS, speed tests, ports)
	Password  string
	VerifyTLS bool

	Listen       string
	PollInterval time.Duration // fast data: WAN, clients, devices
	SlowInterval time.Duration // slow data: DPI, events, IPS, speed tests
	DataDir      string        // throughput history is kept here
	HistoryDays  int           // how long the chart history is kept

	SpeedtestThreshold float64 // Mbps; lower downloads are flagged

	DashUser string // optional basic auth in front of the dashboard
	DashPass string

	Notify Notify

	// AdGuard Home, or AdGuard Admin (aa) for the whole fleet: anything that
	// answers /control/stats with basic auth.
	AdGuardURL, AdGuardUser, AdGuardPass string
	AdGuardVerifyTLS                     bool

	Metrics        bool // Prometheus /metrics
	MetricsClients bool // include one series per client (many)

	Debug       bool   // exposes /api/debug/probe
	UpdateCheck bool   // ask GitHub for newer releases
	UpdateRepo  string // owner/name on GitHub
}

func Load() (Config, error) {
	c := Config{
		Host:               strings.TrimRight(env("UNIFI_HOST", ""), "/"),
		Site:               env("UNIFI_SITE", "default"),
		APIKey:             env("UNIFI_API_KEY", ""),
		User:               env("UNIFI_USER", ""),
		Password:           env("UNIFI_PASS", ""),
		VerifyTLS:          envBool("UNIFI_VERIFY_TLS", false),
		Listen:             env("LISTEN", ":8080"),
		PollInterval:       envDur("POLL_INTERVAL", 10*time.Second),
		SlowInterval:       envDur("SLOW_INTERVAL", 60*time.Second),
		DataDir:            env("DATA_DIR", "/data"),
		HistoryDays:        int(envFloat("HISTORY_DAYS", 30)),
		SpeedtestThreshold: envFloat("SPEEDTEST_THRESHOLD_MBPS", 0),
		DashUser:           env("DASH_USER", ""),
		DashPass:           env("DASH_PASS", ""),
		Notify: Notify{
			PublicURL:     env("PUBLIC_URL", ""),
			Events:        splitList(env("NOTIFY_EVENTS", "")),
			Grace:         envDur("NOTIFY_GRACE", 60*time.Second),
			NtfyURL:       env("NOTIFY_NTFY_URL", ""),
			NtfyToken:     env("NOTIFY_NTFY_TOKEN", ""),
			TelegramToken: env("NOTIFY_TELEGRAM_TOKEN", ""),
			TelegramChat:  env("NOTIFY_TELEGRAM_CHAT", ""),
			SMTPHost:      env("NOTIFY_SMTP_HOST", ""),
			SMTPPort:      env("NOTIFY_SMTP_PORT", "587"),
			SMTPUser:      env("NOTIFY_SMTP_USER", ""),
			SMTPPass:      env("NOTIFY_SMTP_PASS", ""),
			SMTPFrom:      env("NOTIFY_SMTP_FROM", ""),
			SMTPTo:        splitList(env("NOTIFY_SMTP_TO", "")),
			SMTPSecure:    strings.ToLower(env("NOTIFY_SMTP_SECURITY", "starttls")),
			AppriseURL:    env("NOTIFY_APPRISE_URL", ""),
			AppriseURLs:   env("NOTIFY_APPRISE_URLS", ""),
			AppriseTag:    env("NOTIFY_APPRISE_TAG", ""),
			WebhookURL:    env("NOTIFY_WEBHOOK_URL", ""),
		},
		AdGuardURL:       strings.TrimRight(env("ADGUARD_URL", ""), "/"),
		AdGuardUser:      env("ADGUARD_USER", ""),
		AdGuardPass:      env("ADGUARD_PASS", ""),
		AdGuardVerifyTLS: envBool("ADGUARD_VERIFY_TLS", true),
		Metrics:          envBool("METRICS", true),
		MetricsClients:   envBool("METRICS_CLIENTS", false),
		Debug:            envBool("DEBUG", false),
		UpdateCheck:      envBool("UPDATE_CHECK", true),
		UpdateRepo:       env("UPDATE_REPO", "westridaz/unifi-dashboard"),
	}
	if c.Host == "" {
		return c, fmt.Errorf("UNIFI_HOST is required, e.g. https://192.168.1.1")
	}
	if !strings.HasPrefix(c.Host, "http") {
		c.Host = "https://" + c.Host
	}
	if c.APIKey == "" && c.User == "" {
		return c, fmt.Errorf("set UNIFI_API_KEY, or UNIFI_USER and UNIFI_PASS (or both)")
	}
	if c.User != "" && c.Password == "" {
		return c, fmt.Errorf("UNIFI_PASS is required when UNIFI_USER is set")
	}
	if c.HistoryDays < 1 {
		c.HistoryDays = 1
	}
	if c.PollInterval < 2*time.Second {
		c.PollInterval = 2 * time.Second
	}
	return c, nil
}

// Notify holds the notification channels; each is used when filled in.
type Notify struct {
	PublicURL string        // the dashboard's address, linked from messages
	Events    []string      // which events to send; empty: all
	Grace     time.Duration // how long down/offline must last before a message

	NtfyURL, NtfyToken             string
	TelegramToken, TelegramChat    string
	SMTPHost, SMTPPort, SMTPUser   string
	SMTPPass, SMTPFrom, SMTPSecure string
	SMTPTo                         []string
	AppriseURL, AppriseURLs        string
	AppriseTag                     string
	WebhookURL                     string
}

// Mode says which data sources are in use.
func (c Config) Mode() string {
	switch {
	case c.User != "" && c.APIKey != "":
		return "api-key+user"
	case c.User != "":
		return "user"
	default:
		return "api-key"
	}
}

func splitList(v string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		out = append(out, p)
	}
	return out
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func envBool(k string, def bool) bool {
	v, err := strconv.ParseBool(env(k, strconv.FormatBool(def)))
	if err != nil {
		return def
	}
	return v
}

func envDur(k string, def time.Duration) time.Duration {
	v := env(k, "")
	if v == "" {
		return def
	}
	if d, err := time.ParseDuration(v); err == nil {
		return d
	}
	if n, err := strconv.Atoi(v); err == nil {
		return time.Duration(n) * time.Second
	}
	return def
}

func envFloat(k string, def float64) float64 {
	v, err := strconv.ParseFloat(env(k, ""), 64)
	if err != nil {
		return def
	}
	return v
}
