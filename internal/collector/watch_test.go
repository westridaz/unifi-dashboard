package collector

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/westridaz/unifi-dashboard/internal/notify"
)

type fakeSender struct {
	mu  sync.Mutex
	got []notify.Message
	wg  *sync.WaitGroup
}

func (f *fakeSender) Name() string { return "fake" }
func (f *fakeSender) Send(_ context.Context, m notify.Message) error {
	f.mu.Lock()
	f.got = append(f.got, m)
	f.mu.Unlock()
	f.wg.Done()
	return nil
}

// harness feeds snapshots to a watcher and returns the titles each one sent.
type harness struct {
	t    *testing.T
	f    *fakeSender
	w    *watcher
	now  time.Time
	wg   sync.WaitGroup
	seen int
}

func newHarness(t *testing.T) *harness {
	h := &harness{t: t, now: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)}
	h.f = &fakeSender{wg: &h.wg}
	h.w = newWatcher(notify.New([]notify.Sender{h.f}, nil), time.Minute, "http://dash:8082")
	return h
}

func (h *harness) step(after time.Duration, s Snapshot, expect int) []string {
	h.t.Helper()
	h.now = h.now.Add(after)
	s.UpdatedAt = h.now
	if s.Sources == nil {
		s.Sources = map[string]string{"overview": "ok"}
	}
	h.wg.Add(expect)
	h.w.observe(&s)
	done := make(chan struct{})
	go func() { h.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		h.t.Fatalf("expected %d messages, got fewer", expect)
	}
	time.Sleep(20 * time.Millisecond) // catch unexpected extra messages
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if len(h.f.got)-h.seen != expect {
		var all []string
		for _, m := range h.f.got[h.seen:] {
			all = append(all, m.Title)
		}
		h.t.Fatalf("expected %d messages, got %d: %v", expect, len(h.f.got)-h.seen, all)
	}
	var titles []string
	for _, m := range h.f.got[h.seen:] {
		titles = append(titles, m.Title+" | "+m.Body)
	}
	h.seen = len(h.f.got)
	return titles
}

func snap(onLTE, wanUp bool, devOnline bool, alerts ...Alert) Snapshot {
	return Snapshot{
		WAN: WAN{Links: []Link{
			{Name: "WAN", Kind: "ethernet", ISP: "KPN", Up: wanUp, Active: !onLTE},
			{Name: "LTE failover", Kind: "lte", ISP: "Mobile Co", Up: true, Active: onLTE},
		}},
		Devices: []Device{
			{ID: "g", Name: "ROUTER", Model: "UDMPROSE", Online: true},
			{ID: "ap1", Name: "AP 1 (MK)", Model: "U7LT", IP: "10.0.1.11", Online: devOnline},
		},
		Alerts: alerts,
	}
}

func TestWatcherFailoverDevicesThreats(t *testing.T) {
	h := newHarness(t)
	h.step(0, snap(false, true, true), 0) // first look: nothing

	got := h.step(10*time.Second, snap(true, false, true), 1)
	if !strings.Contains(got[0], "Internet switched to LTE backup") || !strings.Contains(got[0], "KPN is down") {
		t.Fatalf("failover: %v", got)
	}
	// WAN down long enough: covered by the failover message, so no extra
	h.step(2*time.Minute, snap(true, false, true), 0)
	got = h.step(10*time.Minute, snap(false, true, true), 2)
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "back on the main line") || !strings.Contains(joined, "after 12 min on LTE") || !strings.Contains(joined, "KPN is back up") {
		t.Fatalf("recovery: %v", got)
	}

	// A device blip shorter than the grace period stays quiet.
	h.step(10*time.Second, snap(false, true, false), 0)
	h.step(10*time.Second, snap(false, true, true), 0)
	// Offline long enough: one message, then one when it's back.
	h.step(10*time.Second, snap(false, true, false), 0)
	got = h.step(70*time.Second, snap(false, true, false), 1)
	if !strings.Contains(got[0], "AP 1 (MK) is offline") {
		t.Fatalf("offline: %v", got)
	}
	h.step(10*time.Second, snap(false, true, false), 0)
	got = h.step(5*time.Minute, snap(false, true, true), 1)
	if !strings.Contains(got[0], "back online") || !strings.Contains(got[0], "offline for 6 min") {
		t.Fatalf("online: %v", got)
	}

	// Threats: only new high ones, grouped per poll.
	t0 := h.now.UnixMilli()
	got = h.step(10*time.Second, snap(false, true, true,
		Alert{Time: t0 + 1, Severity: "High", Signature: "Threat detected · Intrusion prevention", Source: "203.0.113.9", Dest: "10.0.10.30", Action: "Detected"},
		Alert{Time: t0 + 2, Severity: "High", Signature: "Threat detected · Intrusion prevention", Source: "203.0.113.9", Dest: "10.0.10.31", Action: "Detected"},
		Alert{Time: t0 + 3, Severity: "Low"}), 1)
	if !strings.Contains(got[0], "2 threats detected") {
		t.Fatalf("threats: %v", got)
	}
	h.step(10*time.Second, snap(false, true, true, Alert{Time: t0 + 2, Severity: "High"}), 0)
}

func TestWatcherConsoleAndUpdates(t *testing.T) {
	h := newHarness(t)
	h.step(0, snap(false, true, true), 0)
	down := Snapshot{Sources: map[string]string{"overview": "login: rate-limited"}}
	h.step(10*time.Second, down, 0)
	got := h.step(2*time.Minute, down, 1)
	if !strings.Contains(got[0], "can't reach the console") {
		t.Fatalf("console: %v", got)
	}
	h.step(10*time.Second, snap(false, true, true), 1) // reachable again

	s := snap(false, true, true)
	s.Devices[1].Upgrade, s.Devices[1].Version = "6.7.35", "6.7.31"
	got = h.step(10*time.Second, s, 1)
	if !strings.Contains(got[0], "Firmware update for AP 1 (MK)") {
		t.Fatalf("update: %v", got)
	}
	h.step(10*time.Second, s, 0) // only once
}

func TestNotifyEventsFilter(t *testing.T) {
	n := notify.New([]notify.Sender{&fakeSender{}}, []string{"failover", "device"})
	if !n.Enabled("failover") || n.Enabled("threat") || !n.Enabled("test") {
		t.Fatal("event filter wrong")
	}
}
