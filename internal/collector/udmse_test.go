package collector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/westridaz/unifi-dashboard/internal/config"
)

// fakeUDMSE answers like the UDM SE these fixtures came from (UniFi OS 6,
// Network 9+): no stat/ips/event, threats in the system log, traffic via
// v2/traffic, LTE backup only in uptime_stats, and empty history reports.
func fakeUDMSE(t *testing.T) *httptest.Server {
	t.Helper()
	dir := filepath.Join("testdata", "udmse")
	file := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("fixture %s: %v", name, err)
		}
		return b
	}
	legacy := map[string]string{
		"stat/health": "stat_health.json", "stat/device": "stat_device.json", "stat/sta": "stat_sta.json",
		"rest/networkconf": "rest_networkconf.json", "rest/user": "rest_user.json",
		"get/setting/ips": "get_setting_ips.json",
		"stat/event":      "empty.json", "stat/sitedpi": "empty.json",
		"stat/report/archive.speedtest": "empty.json",
		"stat/report/5minutes.site":     "empty.json", "stat/report/5minutes.gw": "empty.json",
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/login" {
			http.SetCookie(w, &http.Cookie{Name: "TOKEN", Value: "x", Path: "/"})
			w.Header().Set("X-Csrf-Token", "csrf")
			return
		}
		if c, err := r.Cookie("TOKEN"); err != nil || c.Value != "x" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if p, ok := strings.CutPrefix(r.URL.Path, "/proxy/network/api/s/default/"); ok {
			if f, ok := legacy[p]; ok {
				w.Write(file(f))
				return
			}
			http.NotFound(w, r) // stat/ips/event among others
			return
		}
		if p, ok := strings.CutPrefix(r.URL.Path, "/proxy/network/v2/api/site/default/"); ok {
			f := "v2_" + strings.ReplaceAll(p, "/", "_") + ".json"
			if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
				w.Write(file(f))
				return
			}
		}
		http.NotFound(w, r)
	}))
}

func TestUDMSESnapshot(t *testing.T) {
	srv := fakeUDMSE(t)
	defer srv.Close()
	col := New(config.Config{
		Host: srv.URL, Site: "default", User: "dash", Password: "pw",
		PollInterval: 10 * time.Second, SlowInterval: time.Minute, DataDir: t.TempDir(),
	})
	col.poll(context.Background())
	s := col.snap

	for _, k := range []string{"overview", "clients", "devices", "events", "alerts", "apps"} {
		if s.Sources[k] != "ok" {
			t.Errorf("source %s = %q", k, s.Sources[k])
		}
	}

	// WAN + LTE failover reported only in uptime_stats.
	if len(s.WAN.Links) != 2 {
		t.Fatalf("links %+v", s.WAN.Links)
	}
	wan, lte := s.WAN.Links[0], s.WAN.Links[1]
	if !wan.Active || wan.ISP != "Fiber ISP" || wan.Latency != 5 {
		t.Errorf("wan link %+v", wan)
	}
	if lte.Name != "LTE failover" || lte.Kind != "lte" || lte.Active || !lte.Up || lte.Latency != 116 {
		t.Errorf("lte link %+v", lte)
	}
	if !s.WAN.IPv6 || s.WAN.ISP != "Fiber ISP" {
		t.Errorf("wan %+v", s.WAN)
	}

	// The U-LTE Pro reports type "uap"; the switch's stray lte_ field must not win.
	l := s.WAN.LTE
	if l == nil || l.Model != "ULTEPEU" || l.Operator != "Mobile Co" || l.Band != "B3" || l.RSRP != -92 || l.Bars != 3 {
		t.Fatalf("lte %+v", l)
	}
	if !l.Connected { // says false itself; the failover monitor says it's up
		t.Error("lte should count as connected")
	}
	types := map[string]string{}
	for _, d := range s.Devices {
		types[d.Name] = d.Type
	}
	if types["LTE"] != "lte" || types["SWITCH 1 (MK)"] != "switch" || types["ROUTER"] != "gateway" || types["AP 1 (MK)"] != "ap" {
		t.Errorf("device types %v", types)
	}
	if s.Counts.Updates != 1 || s.Gateway.Temp != 46 {
		t.Errorf("updates %d, temp %v", s.Counts.Updates, s.Gateway.Temp)
	}

	// A client with only a VLAN gets that VLAN's network name.
	for _, c := range s.Clients {
		if c.Name == "guest-phone" && c.Network != "Trusted" {
			t.Errorf("guest-phone network %q", c.Network)
		}
	}

	// Threats from the system log, labelled without a signature field.
	if s.Threats.Count7d != 1 || len(s.Alerts) != 1 || s.Threats.Mode != "Detection" {
		t.Fatalf("threats %+v alerts %+v", s.Threats, s.Alerts)
	}
	a := s.Alerts[0]
	if a.Severity != "High" || a.Signature != "Threat detected · Intrusion prevention" || a.Source != "203.0.113.9" || a.Dest != "10.0.10.30" || a.Action != "Detected" {
		t.Errorf("alert %+v", a)
	}

	// Events read as sentences.
	found := false
	for _, e := range s.Events {
		if e.Message == "Philips-hue was blocked from accessing ROUTER by the Block Untrusted to GW Firewall Policy." {
			found = true
		}
	}
	if !found {
		t.Errorf("events %+v", s.Events)
	}

	// Traffic per category from v2/traffic.
	if len(s.Apps) < 2 || s.Apps[0].Name != "Peer-to-peer" || s.Apps[1].Name != "Unknown" {
		t.Errorf("apps %+v", s.Apps)
	}
	for _, app := range s.Apps {
		if app.Name == "Streaming media" && app.Bytes != 12.7e9 {
			t.Errorf("streaming %v", app.Bytes)
		}
	}

	// No speed-test history: the gateway's last result stands in.
	if len(s.SpeedTests) != 1 || s.SpeedTests[0].Down != 1686.2 {
		t.Errorf("speed tests %+v", s.SpeedTests)
	}
}
