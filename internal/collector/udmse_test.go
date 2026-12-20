package collector

import (
	"context"
	"encoding/json"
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
				w.Write(recent(file(f)))
				return
			}
		}
		http.NotFound(w, r)
	}))
}

// recent moves the system log's timestamps so the newest entry is a minute
// old, keeping their spacing: the collector only keeps 24 hours of log.
func recent(b []byte) []byte {
	var doc map[string]any
	if json.Unmarshal(b, &doc) != nil {
		return b
	}
	rows, ok := doc["data"].([]any)
	if !ok {
		return b
	}
	newest := 0.0
	for _, r := range rows {
		if ts, ok := r.(map[string]any)["timestamp"].(float64); ok && ts > newest {
			newest = ts
		}
	}
	shift := float64(time.Now().Add(-time.Minute).UnixMilli()) - newest
	for _, r := range rows {
		m := r.(map[string]any)
		if ts, ok := m["timestamp"].(float64); ok {
			m["timestamp"] = ts + shift
		}
	}
	out, _ := json.Marshal(doc)
	return out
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

	// Access point radios and SSIDs; switch ports with what's plugged in.
	var ap, sw Device
	for _, d := range s.Devices {
		switch d.ID {
		case "a1":
			ap = d
		case "s1":
			sw = d
		}
	}
	if len(ap.Radios) != 2 || ap.Radios[0].Band != "2.4 GHz" || ap.Radios[0].Channel != 6 || ap.Radios[0].Width != "20" || ap.Radios[0].Utilisation != 41 || ap.Radios[1].Satisfaction != -1 {
		t.Errorf("radios %+v", ap.Radios)
	}
	if len(ap.SSIDs) != 3 || ap.SSIDs[0].Name != "Home" || ap.Uplink != "SWITCH 1 (MK) · port 2" || ap.UplinkID != "s1" {
		t.Errorf("ssids %+v uplink %q", ap.SSIDs, ap.Uplink)
	}
	if len(sw.Ports) != 3 || sw.Ports[0].RxBps != 1e6 || sw.Ports[0].Errors != 3 || !sw.Ports[2].Uplink || !sw.Ports[2].SFP {
		t.Errorf("ports %+v", sw.Ports)
	}
	peers := func(p Port) (out []string) {
		for _, x := range p.Peers {
			out = append(out, x.Kind+":"+x.Name)
		}
		return
	}
	if got := strings.Join(peers(sw.Ports[0]), ","); got != "client:kms,client:Philips-hue" {
		t.Errorf("port 1 peers %q", got)
	}
	if got := strings.Join(peers(sw.Ports[1]), ","); got != "device:AP 1 (MK)" {
		t.Errorf("port 2 peers %q", got)
	}

	// Networks: every one, with clients and traffic.
	nets := map[string]Network{}
	for _, n := range s.Networks {
		nets[n.Name] = n
	}
	if n := nets["Trusted"]; n.Clients != 2 || n.Wifi != 2 || n.Subnet != "10.100.0.1/24" || n.RxBps != 1e6 {
		t.Errorf("Trusted %+v", n)
	}
	if n, ok := nets["Cameras"]; !ok || n.Clients != 0 || n.VLAN != 200 {
		t.Errorf("Cameras %+v", n)
	}

	// Firewall blocks from the system log; events per client by MAC.
	if b := s.Blocks; b == nil || b.Total != 1 || b.Clients[0].Name != "Philips-hue" || b.Clients[0].ID != "02:aa:00:00:00:04" ||
		b.Policies[0].Name != "Block Untrusted to GW" || b.Targets[0].Name != "ROUTER" {
		t.Errorf("blocks %+v", s.Blocks)
	}
	if ev := col.Client("02:AA:00:00:00:01").Events; len(ev) != 1 || ev[0].Message != "iPhone roamed." {
		t.Errorf("client events %+v", ev)
	}

	// No speed-test history: the gateway's last result stands in.
	if len(s.SpeedTests) != 1 || s.SpeedTests[0].Down != 1686.2 {
		t.Errorf("speed tests %+v", s.SpeedTests)
	}
}
