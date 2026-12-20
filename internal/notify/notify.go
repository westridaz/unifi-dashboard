// Package notify sends short messages to ntfy, Telegram, e-mail, Apprise
// or a webhook. Every configured channel gets every message.
package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/smtp"
	"strings"
	"sync"
	"time"
)

// Level says how loud a message is.
type Level string

const (
	Info  Level = "info"  // something recovered, an update
	Warn  Level = "warn"  // degraded, still working
	Alert Level = "alert" // something is down
)

type Message struct {
	Event string `json:"event"` // failover, wan, lte, device, threat, console, update, test
	Level Level  `json:"level"`
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url,omitempty"` // the dashboard, for a tap-through
}

type Sender interface {
	Name() string
	Send(ctx context.Context, m Message) error
}

// Sent is one delivery attempt, kept for the UI.
type Sent struct {
	Time    time.Time `json:"time"`
	Event   string    `json:"event"`
	Title   string    `json:"title"`
	Channel string    `json:"channel"`
	Error   string    `json:"error,omitempty"`
}

type Notifier struct {
	senders []Sender
	events  map[string]bool // empty: all

	mu      sync.Mutex
	log     []Sent
	lastTst time.Time
}

func New(senders []Sender, events []string) *Notifier {
	n := &Notifier{senders: senders, events: map[string]bool{}}
	for _, e := range events {
		if e = strings.TrimSpace(strings.ToLower(e)); e != "" {
			n.events[e] = true
		}
	}
	return n
}

func (n *Notifier) Channels() []string {
	var out []string
	for _, s := range n.senders {
		out = append(out, s.Name())
	}
	return out
}

func (n *Notifier) Enabled(event string) bool {
	return len(n.senders) > 0 && (len(n.events) == 0 || n.events[event] || event == "test")
}

// Send delivers to every channel in the background.
func (n *Notifier) Send(m Message) {
	if !n.Enabled(m.Event) {
		return
	}
	for _, s := range n.senders {
		go func(s Sender) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			err := s.Send(ctx, m)
			rec := Sent{Time: time.Now(), Event: m.Event, Title: m.Title, Channel: s.Name()}
			if err != nil {
				rec.Error = err.Error()
				log.Printf("notify %s: %v", s.Name(), err)
			}
			n.mu.Lock()
			n.log = append(n.log, rec)
			if len(n.log) > 50 {
				n.log = n.log[len(n.log)-50:]
			}
			n.mu.Unlock()
		}(s)
	}
}

// Test sends a test message, at most once a minute.
func (n *Notifier) Test(url string) error {
	n.mu.Lock()
	if time.Since(n.lastTst) < time.Minute {
		n.mu.Unlock()
		return fmt.Errorf("a test was just sent; wait a minute")
	}
	n.lastTst = time.Now()
	n.mu.Unlock()
	if len(n.senders) == 0 {
		return fmt.Errorf("no notification channel is configured")
	}
	n.Send(Message{Event: "test", Level: Info, Title: "Test from the UniFi dashboard", Body: "Notifications work. You'll get a message like this when something changes on your network.", URL: url})
	return nil
}

func (n *Notifier) Log() []Sent {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]Sent, len(n.log))
	for i := range n.log {
		out[i] = n.log[len(n.log)-1-i]
	}
	return out
}

var hc = &http.Client{Timeout: 15 * time.Second}

func post(ctx context.Context, url string, body []byte, headers map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func emoji(l Level) string {
	switch l {
	case Alert:
		return "🔴"
	case Warn:
		return "🟠"
	}
	return "🟢"
}

// ---------- ntfy ----------

type Ntfy struct{ URL, Token string }

func (Ntfy) Name() string { return "ntfy" }
func (s Ntfy) Send(ctx context.Context, m Message) error {
	prio := map[Level]string{Alert: "high", Warn: "default", Info: "low"}[m.Level]
	tags := map[Level]string{Alert: "rotating_light", Warn: "warning", Info: "white_check_mark"}[m.Level]
	h := map[string]string{"Title": m.Title, "Priority": prio, "Tags": tags + ",unifi"}
	if m.URL != "" {
		h["Click"] = m.URL
	}
	if s.Token != "" {
		h["Authorization"] = "Bearer " + s.Token
	}
	return post(ctx, s.URL, []byte(m.Body), h)
}

// ---------- Telegram ----------

type Telegram struct{ Token, Chat string }

var telegramAPI = "https://api.telegram.org" // replaced in tests

func (Telegram) Name() string { return "telegram" }
func (s Telegram) Send(ctx context.Context, m Message) error {
	text := fmt.Sprintf("%s <b>%s</b>\n%s", emoji(m.Level), html.EscapeString(m.Title), html.EscapeString(m.Body))
	if m.URL != "" {
		text += fmt.Sprintf("\n<a href=\"%s\">Open dashboard</a>", html.EscapeString(m.URL))
	}
	b, _ := json.Marshal(map[string]any{"chat_id": s.Chat, "text": text, "parse_mode": "HTML", "disable_web_page_preview": true, "disable_notification": m.Level == Info})
	return post(ctx, telegramAPI+"/bot"+s.Token+"/sendMessage", b, map[string]string{"Content-Type": "application/json"})
}

// ---------- e-mail ----------

type Email struct {
	Host, Port, User, Pass, From string
	To                           []string
	Security                     string // starttls (default) | tls | none
}

func (Email) Name() string { return "email" }
func (s Email) Send(ctx context.Context, m Message) error {
	addr := net.JoinHostPort(s.Host, s.Port)
	var msg bytes.Buffer
	fmt.Fprintf(&msg, "From: %s\r\nTo: %s\r\nSubject: %s %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n",
		s.From, strings.Join(s.To, ", "), emoji(m.Level), m.Title, time.Now().Format(time.RFC1123Z), m.Body)
	if m.URL != "" {
		fmt.Fprintf(&msg, "\r\n%s\r\n", m.URL)
	}
	d := net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	var err error
	if s.Security == "tls" {
		conn, err = tls.DialWithDialer(&d, "tcp", addr, &tls.Config{ServerName: s.Host})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if s.Security != "tls" && s.Security != "none" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("server offers no STARTTLS; set NOTIFY_SMTP_SECURITY=tls or none")
		}
		if err := c.StartTLS(&tls.Config{ServerName: s.Host}); err != nil {
			return err
		}
	}
	if s.User != "" {
		if err := c.Auth(smtp.PlainAuth("", s.User, s.Pass, s.Host)); err != nil {
			return err
		}
	}
	if err := c.Mail(s.From); err != nil {
		return err
	}
	for _, to := range s.To {
		if err := c.Rcpt(to); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg.Bytes()); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// ---------- Apprise API ----------

// Apprise posts to an Apprise API server: either /notify/<key> (URLs kept in
// Apprise) or /notify with URLs sent along.
type Apprise struct {
	URL  string
	URLs string // optional, comma separated apprise URLs
	Tag  string // optional, for keys with tagged URLs
}

func (Apprise) Name() string { return "apprise" }
func (s Apprise) Send(ctx context.Context, m Message) error {
	typ := map[Level]string{Alert: "failure", Warn: "warning", Info: "info"}[m.Level]
	body := m.Body
	if m.URL != "" {
		body += "\n" + m.URL
	}
	p := map[string]any{"title": m.Title, "body": body, "type": typ}
	if s.URLs != "" {
		p["urls"] = s.URLs
	}
	if s.Tag != "" {
		p["tag"] = s.Tag
	}
	b, _ := json.Marshal(p)
	return post(ctx, s.URL, b, map[string]string{"Content-Type": "application/json"})
}

// ---------- webhook ----------

type Webhook struct{ URL string }

func (Webhook) Name() string { return "webhook" }
func (s Webhook) Send(ctx context.Context, m Message) error {
	b, _ := json.Marshal(m)
	return post(ctx, s.URL, b, map[string]string{"Content-Type": "application/json"})
}
