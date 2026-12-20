package collector

import (
	"fmt"
	"strings"
	"time"

	"github.com/westridaz/unifi-dashboard/internal/notify"
)

// watcher compares each snapshot with the last and turns changes into
// messages. Things that go down must stay down for the grace period first,
// so a reboot or a missed poll doesn't page anyone.
type watcher struct {
	n     *notify.Notifier
	grace time.Duration
	url   string

	started    bool
	onLTE      bool
	lteSince   time.Time
	wanDown    pending
	lteDown    pending
	console    pending
	devices    map[string]*pending // by device ID
	lastThreat int64
	updates    map[string]bool // device+version already announced
	release    string
}

// pending is a condition that may become a message once it has lasted.
type pending struct {
	since time.Time // zero: not happening
	sent  bool      // the "down" message went out
}

func newWatcher(n *notify.Notifier, grace time.Duration, url string) *watcher {
	return &watcher{n: n, grace: grace, url: url, devices: map[string]*pending{}, updates: map[string]bool{}}
}

// check updates p for whether the condition holds now. It returns "down"
// once the condition has lasted the grace period, "up" when it clears after
// a "down" was sent, and "" otherwise.
func (p *pending) check(now time.Time, holds bool, grace time.Duration) string {
	switch {
	case holds && p.since.IsZero():
		p.since = now
	case !holds && !p.since.IsZero():
		wasSent := p.sent
		*p = pending{}
		if wasSent {
			return "up"
		}
		return ""
	}
	if holds && !p.sent && now.Sub(p.since) >= grace {
		p.sent = true
		return "down"
	}
	return ""
}

func (w *watcher) send(event string, l notify.Level, title, body string) {
	w.n.Send(notify.Message{Event: event, Level: l, Title: title, Body: body, URL: w.url})
}

func (w *watcher) observe(s *Snapshot) {
	if w == nil || w.n == nil {
		return
	}
	now := s.UpdatedAt
	consoleOK := s.Sources["overview"] == "ok"

	// The console itself.
	switch w.console.check(now, !consoleOK, w.grace*2) {
	case "down":
		w.send("console", notify.Alert, "Dashboard can't reach the console", "No data from the UniFi console since "+w.console.since.Format("15:04")+": "+s.Sources["overview"])
	case "up":
		w.send("console", notify.Info, "Console reachable again", "The dashboard is reading the UniFi console again.")
	}
	if !consoleOK {
		return // no reliable data to compare
	}

	var primary, lte *Link
	for i := range s.WAN.Links {
		l := &s.WAN.Links[i]
		if l.Kind == "lte" && lte == nil {
			lte = l
		} else if l.Kind != "lte" && primary == nil {
			primary = l
		}
	}
	onLTE := lte != nil && lte.Active

	if !w.started {
		// First look: remember the current state, announce nothing.
		w.started, w.onLTE = true, onLTE
		if onLTE {
			w.lteSince = now
		}
		for _, d := range s.Devices {
			p := &pending{}
			if !d.Online {
				p.since, p.sent = now, true // already down: only report recovery
			}
			w.devices[d.ID] = p
			if d.Upgrade != "" {
				w.updates[d.ID+d.Upgrade] = true
			}
		}
		for _, a := range s.Alerts {
			w.lastThreat = max(w.lastThreat, a.Time)
		}
		w.release = s.Version.Latest
		return
	}

	// Failover to LTE and back.
	if onLTE != w.onLTE {
		w.onLTE = onLTE
		if onLTE {
			w.lteSince = now
			body := "Traffic now goes over the mobile backup"
			if lte.ISP != "" {
				body += " (" + lte.ISP + ")"
			}
			if primary != nil {
				body += ". " + linkLabel(primary) + " is " + map[bool]string{true: "up but not in use", false: "down"}[primary.Up]
			}
			w.send("failover", notify.Alert, "Internet switched to LTE backup", body+".")
		} else {
			body := "Traffic is back on " + linkLabel(primary)
			if !w.lteSince.IsZero() {
				body += " after " + shortDur(now.Sub(w.lteSince)) + " on LTE"
			}
			w.send("failover", notify.Info, "Internet back on the main line", body+".")
		}
	}

	// Main line down (when it isn't already covered by the failover message).
	if primary != nil {
		switch w.wanDown.check(now, !primary.Up, w.grace) {
		case "down":
			if !onLTE {
				w.send("wan", notify.Alert, linkLabel(primary)+" is down", "The main internet connection has been down since "+w.wanDown.since.Format("15:04")+".")
			}
		case "up":
			w.send("wan", notify.Info, linkLabel(primary)+" is back up", "The main internet connection is up again.")
		}
	}

	// LTE backup unavailable while on standby: the safety net is gone.
	if lte != nil {
		switch w.lteDown.check(now, !lte.Up, w.grace*5) {
		case "down":
			w.send("lte", notify.Warn, "LTE backup unavailable", "The mobile backup hasn't reached the internet since "+w.lteDown.since.Format("15:04")+". A failure of the main line would now take you offline.")
		case "up":
			w.send("lte", notify.Info, "LTE backup available again", "The mobile backup reaches the internet again.")
		}
	}

	// Devices offline and back.
	seen := map[string]bool{}
	for _, d := range s.Devices {
		seen[d.ID] = true
		p := w.devices[d.ID]
		if p == nil {
			p = &pending{}
			w.devices[d.ID] = p
		}
		since := p.since
		switch p.check(now, !d.Online, w.grace) {
		case "down":
			w.send("device", notify.Alert, d.Name+" is offline", fmt.Sprintf("%s (%s, %s) has been offline since %s.", d.Name, model(d.Model), d.IP, p.since.Format("15:04")))
		case "up":
			w.send("device", notify.Info, d.Name+" is back online", fmt.Sprintf("%s was offline for %s.", d.Name, shortDur(now.Sub(since))))
		}
		if d.Upgrade != "" && !w.updates[d.ID+d.Upgrade] {
			w.updates[d.ID+d.Upgrade] = true
			to := ""
			if d.Upgrade != "available" {
				to = " to " + d.Upgrade
			}
			w.send("update", notify.Info, "Firmware update for "+d.Name, fmt.Sprintf("%s (%s) can be updated from %s%s.", d.Name, model(d.Model), d.Version, to))
		}
	}
	for id := range w.devices {
		if !seen[id] {
			delete(w.devices, id) // removed from the console
		}
	}

	// New high-severity threats: one message per poll.
	var fresh []Alert
	newest := w.lastThreat
	for _, a := range s.Alerts {
		if a.Time > w.lastThreat {
			newest = max(newest, a.Time)
			if a.Severity == "High" {
				fresh = append(fresh, a)
			}
		}
	}
	w.lastThreat = newest
	if len(fresh) > 0 {
		a := fresh[0]
		title := "Threat detected"
		if len(fresh) > 1 {
			title = fmt.Sprintf("%d threats detected", len(fresh))
		}
		body := fmt.Sprintf("%s: %s → %s (%s).", a.Signature, a.Source, a.Dest, strings.ToLower(a.Action))
		if len(fresh) > 1 {
			body = "Latest: " + body
		}
		w.send("threat", notify.Alert, title, body)
	}

	// A new dashboard release.
	if tag := s.Version.Latest; tag != "" && tag != w.release {
		w.release = tag
		if s.Version.Available {
			w.send("update", notify.Info, "Dashboard "+tag+" is available", "Update with: docker compose pull && docker compose up -d")
		}
	}
}

func linkLabel(l *Link) string {
	if l == nil {
		return "the main line"
	}
	if l.ISP != "" {
		return l.ISP
	}
	return l.Name
}

func shortDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

var modelNames = map[string]string{"UDMPROSE": "UDM SE", "UDMPRO": "UDM Pro", "ULTEPEU": "U-LTE Pro", "ULTEPUS": "U-LTE Pro"}

func model(m string) string {
	if n, ok := modelNames[m]; ok {
		return n
	}
	return m
}
