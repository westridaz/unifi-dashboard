// Package collector polls the console and keeps the latest Snapshot.
package collector

import (
	"context"
	"encoding/json"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/westridaz/unifi-dashboard/internal/config"
	"github.com/westridaz/unifi-dashboard/internal/history"
	"github.com/westridaz/unifi-dashboard/internal/notify"
	"github.com/westridaz/unifi-dashboard/internal/unifi"
	"github.com/westridaz/unifi-dashboard/internal/version"
)

const historyWindow = 24 * time.Hour

type Collector struct {
	cfg config.Config
	c   *unifi.Client

	mu   sync.RWMutex
	snap Snapshot
	subs map[chan []byte]struct{}

	hist        *history.Store
	siteID      string // Integration API site id
	lastSlow    time.Time
	slow        slowData
	gwMAC       string
	counters    map[string]counter // port byte counters from the last poll
	logCache    []logEntry         // system log, 24 h, newest first
	logOK       bool
	clientsHist *history.Clients
	lteSignal   *history.Signal
	versionInfo func() version.Info
	watch       *watcher
	uplinkTest  *SpeedTest // last speed test the gateway reports, when no history is available
	filled      bool       // tried loading history from the console
}

type slowData struct {
	events  []Event
	alerts  []Alert
	threats Threats
	apps    []App
	tests   []SpeedTest
	blocks  *Blocks
	dns     *DNS
	sources map[string]string
}

func New(cfg config.Config) *Collector {
	return &Collector{
		cfg:  cfg,
		c:    unifi.New(cfg.Host, cfg.Site, cfg.APIKey, cfg.User, cfg.Password, cfg.VerifyTLS),
		subs: map[chan []byte]struct{}{},
		snap: Snapshot{Mode: cfg.Mode(), Site: cfg.Site, Sources: map[string]string{"overview": "starting"}},
		slow: slowData{sources: map[string]string{}},
	}
}

type counter struct {
	t      time.Time
	rx, tx float64
}

// counterRate turns byte counters into bits per second since the last poll.
func (col *Collector) counterRate(key string, now time.Time, rx, tx float64) (float64, float64) {
	if col.counters == nil {
		col.counters = map[string]counter{}
	}
	prev, ok := col.counters[key]
	col.counters[key] = counter{t: now, rx: rx, tx: tx}
	dt := now.Sub(prev.t).Seconds()
	if !ok || dt <= 0 || rx < prev.rx || tx < prev.tx { // first look, or the counter reset
		return 0, 0
	}
	return (rx - prev.rx) * 8 / dt, (tx - prev.tx) * 8 / dt
}

// SetNotifier turns on notifications for changes between polls.
func (col *Collector) SetNotifier(n *notify.Notifier) {
	col.watch = newWatcher(n, col.cfg.Notify.Grace, col.cfg.Notify.PublicURL)
}

// SetVersion gives the collector a source for the running and latest version.
func (col *Collector) SetVersion(f func() version.Info) { col.versionInfo = f }

// Snapshot returns the latest snapshot as JSON.
// Snapshot returns the latest snapshot. Treat it as read-only.
func (col *Collector) Snapshot() Snapshot {
	col.mu.RLock()
	defer col.mu.RUnlock()
	return col.snap
}

func (col *Collector) JSON() []byte {
	col.mu.RLock()
	defer col.mu.RUnlock()
	b, _ := json.Marshal(col.snap)
	return b
}

// Subscribe returns a channel that receives every new snapshot.
func (col *Collector) Subscribe() (chan []byte, func()) {
	ch := make(chan []byte, 1)
	col.mu.Lock()
	col.subs[ch] = struct{}{}
	col.mu.Unlock()
	return ch, func() {
		col.mu.Lock()
		delete(col.subs, ch)
		col.mu.Unlock()
	}
}

func (col *Collector) Run(ctx context.Context) {
	if col.hist == nil {
		h, err := history.Open(col.cfg.DataDir, time.Duration(col.cfg.HistoryDays)*24*time.Hour)
		if err != nil {
			log.Printf("history: %v (chart history won't be kept)", err)
		}
		col.hist = h
		col.clientsHist = history.OpenClients(col.cfg.DataDir)
		col.lteSignal = history.OpenSignal(col.cfg.DataDir, time.Duration(col.cfg.HistoryDays)*24*time.Hour)
	}
	t := time.NewTicker(col.cfg.PollInterval)
	defer t.Stop()
	col.poll(ctx)
	for {
		select {
		case <-ctx.Done():
			if col.hist != nil {
				col.hist.Close()
			}
			col.clientsHist.Save()
			col.lteSignal.Close()
			return
		case <-t.C:
			col.poll(ctx)
		}
	}
}

// ClientDetail is everything the client page shows beyond the snapshot.
type ClientDetail struct {
	From   int64                 `json:"from"`
	To     int64                 `json:"to"`
	Step   int64                 `json:"step"`
	Points []history.ClientPoint `json:"points"`
	Events []ClientEvent         `json:"events"`
	LogOK  bool                  `json:"logOk"`
}

func (col *Collector) Client(mac string) ClientDetail {
	from, to, step, pts := col.clientsHist.Query(mac, time.Now(), 288)
	col.mu.RLock()
	ev := col.clientEvents(mac)
	ok := col.logOK
	col.mu.RUnlock()
	if pts == nil {
		pts = []history.ClientPoint{}
	}
	if ev == nil {
		ev = []ClientEvent{}
	}
	return ClientDetail{From: from, To: to, Step: step, Points: pts, Events: ev, LogOK: ok}
}

// LTEDetail is the mobile backup's history.
type LTEDetail struct {
	Periods []history.Period      `json:"periods"`
	Signal  []history.SignalPoint `json:"signal"`
	Days    int                   `json:"days"`
}

func (col *Collector) LTE(days int) LTEDetail {
	now := time.Now()
	d := LTEDetail{Days: days, Periods: []history.Period{}, Signal: col.lteSignal.Since(now.Add(-time.Duration(days) * 24 * time.Hour))}
	if d.Signal == nil {
		d.Signal = []history.SignalPoint{}
	}
	if col.hist != nil {
		if p := col.hist.LTEPeriods(now.Add(-time.Duration(col.cfg.HistoryDays)*24*time.Hour), now); p != nil {
			d.Periods = p
		}
	}
	return d
}

// History returns the chart data for [from, to] in about n points.
func (col *Collector) History(from, to time.Time, n int) (int64, []history.Point) {
	if col.hist == nil {
		return 60, nil
	}
	return col.hist.Query(from, to, n)
}

func (col *Collector) poll(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, col.cfg.PollInterval+30*time.Second)
	defer cancel()

	s := Snapshot{
		UpdatedAt: time.Now(),
		Mode:      col.cfg.Mode(),
		Site:      col.cfg.Site,
		Sources:   map[string]string{},
		Threshold: col.cfg.SpeedtestThreshold,
		Version:   version.Info{Current: version.Version},
		WAN:       WAN{Status: "unknown", Latency: -1},
		Clients:   []Client{}, Networks: []Network{}, Devices: []Device{},
		Events: []Event{}, Alerts: []Alert{}, Apps: []App{}, SpeedTests: []SpeedTest{},
		Gateway: Gateway{CPU: -1, Mem: -1, Temp: -1},
	}

	if col.c.HasUser() {
		col.pollLegacy(ctx, &s)
		// The user login failed: fall back to the API key for the basics.
		if s.Sources["overview"] != "ok" && s.Sources["clients"] != "ok" && col.c.HasKey() {
			userErr := s.Sources["overview"]
			fb := s
			fb.Sources = map[string]string{}
			fb.WAN, fb.Gateway, fb.Counts = WAN{Status: "unknown", Latency: -1}, Gateway{CPU: -1, Mem: -1, Temp: -1}, Counts{}
			fb.Clients, fb.Devices, fb.Networks = []Client{}, []Device{}, []Network{}
			col.pollIntegration(ctx, &fb)
			if fb.Sources["overview"] == "ok" {
				s = fb
				s.Sources["user"] = "read-only user failed, using the API key: " + userErr
			}
		}
		if !col.filled && s.Sources["overview"] == "ok" {
			col.filled = true
			if col.hist != nil && (col.hist.Oldest().IsZero() || col.hist.Oldest().After(time.Now().Add(-time.Hour))) {
				col.prefillHistory(ctx)
			}
		}
		if time.Since(col.lastSlow) >= col.cfg.SlowInterval {
			col.pollSlow(ctx)
			col.lastSlow = time.Now()
		}
	} else {
		col.pollIntegration(ctx, &s)
		for _, k := range []string{"events", "alerts", "apps", "speedtests"} {
			col.slow.sources[k] = "needs a local read-only user (UNIFI_USER)"
		}
	}

	s.Threats = col.slow.threats
	if col.slow.events != nil {
		s.Events = col.slow.events
	}
	if col.slow.alerts != nil {
		s.Alerts = col.slow.alerts
	}
	if col.slow.apps != nil {
		s.Apps = col.slow.apps
	}
	if col.slow.tests != nil {
		s.SpeedTests = col.slow.tests
	}
	s.Blocks = col.slow.blocks
	if d := col.slow.dns; d != nil {
		cp := *d
		cp.Clients = append([]DNSPeer(nil), d.Clients...)
		matchDNSClients(&cp, s.Clients)
		s.DNS = &cp
	}
	if len(s.SpeedTests) == 0 && col.uplinkTest != nil {
		s.SpeedTests = []SpeedTest{*col.uplinkTest}
	}
	for k, v := range col.slow.sources {
		s.Sources[k] = v
	}

	if col.versionInfo != nil {
		s.Version = col.versionInfo()
	}
	if s.Sources["clients"] == "ok" && col.clientsHist != nil {
		for _, c := range s.Clients {
			col.clientsHist.Add(s.UpdatedAt, c.MAC, c.RxBps, c.TxBps, c.Signal)
		}
		col.clientsHist.Tick(s.UpdatedAt)
	}
	if l := s.WAN.LTE; l != nil && col.lteSignal != nil {
		var has uint8
		for i, k := range []string{"rsrp", "rsrq", "rssi", "sinr"} {
			if l.Has[k] {
				has |= 1 << i
			}
		}
		col.lteSignal.Add(s.UpdatedAt, history.SignalPoint{RSRP: l.RSRP, RSRQ: l.RSRQ, RSSI: l.RSSI, SINR: l.SINR, Has: has})
	}
	if s.WAN.HasRates && col.hist != nil {
		onLTE := false
		for _, l := range s.WAN.Links {
			onLTE = onLTE || (l.Kind == "lte" && l.Active)
		}
		col.hist.Add(s.UpdatedAt, s.WAN.RxBps, s.WAN.TxBps, onLTE)
	}
	if col.hist != nil {
		y, m, d := s.UpdatedAt.Date()
		s.WAN.PeakRx, s.WAN.PeakTx = col.hist.Peak(time.Date(y, m, d, 0, 0, 0, 0, s.UpdatedAt.Location()))
	}

	col.watch.observe(&s)

	b, _ := json.Marshal(s)
	col.mu.Lock()
	col.snap = s
	for ch := range col.subs {
		select {
		case ch <- b:
		default: // slow browser: it gets the next one
		}
	}
	col.mu.Unlock()
}

// ---------- legacy API (local user) ----------

func (col *Collector) pollLegacy(ctx context.Context, s *Snapshot) {
	now := s.UpdatedAt
	var wg sync.WaitGroup
	var health, devices, clients, nets, known []map[string]any
	var eh, ed, ec, en error
	wg.Add(4)
	go func() { defer wg.Done(); health, eh = col.c.Legacy(ctx, "stat/health", nil) }()
	go func() { defer wg.Done(); devices, ed = col.c.Legacy(ctx, "stat/device", nil) }()
	go func() { defer wg.Done(); clients, ec = col.c.Legacy(ctx, "stat/sta", nil) }()
	go func() { defer wg.Done(); nets, en = col.c.Legacy(ctx, "rest/networkconf", nil) }()
	wg.Wait()
	known, _ = col.c.Legacy(ctx, "rest/user", nil)
	s.Counts.Known = len(known)

	setSource(s, "overview", eh)
	setSource(s, "devices", ed)
	setSource(s, "clients", ec)
	if en != nil {
		log.Printf("network list: %v", en)
	}

	wanStats := map[string]map[string]any{}
	var gateway, lteDev, lteGuess map[string]any
	for _, h := range health {
		switch str(h, "subsystem") {
		case "wan":
			s.WAN.Status = map[bool]string{true: "ok", false: "down"}[str(h, "status") == "ok"]
			s.WAN.IP = str(h, "wan_ip")
			s.WAN.ISP = str(h, "isp_name", "isp_organization")
			s.WAN.RxBps = num(h, "rx_bytes-r") * 8
			s.WAN.TxBps = num(h, "tx_bytes-r") * 8
			s.WAN.HasRates = has(h, "rx_bytes-r")
			gs := obj(h, "gw_system-stats")
			if has(gs, "cpu") {
				s.Gateway.CPU, s.Gateway.Mem = num(gs, "cpu"), num(gs, "mem")
			}
			s.WAN.Uptime = int64(num(gs, "uptime"))
			s.Gateway.Name, s.Gateway.Version = str(h, "gw_name"), str(h, "gw_version")
			if up := obj(obj(h, "uptime_stats"), "WAN"); s.WAN.Latency < 0 && has(up, "latency_average") {
				s.WAN.Latency = num(up, "latency_average")
			}
			for name, v := range obj(h, "uptime_stats") {
				if m, ok := v.(map[string]any); ok {
					wanStats[strings.ToUpper(name)] = m
				}
			}
		case "www":
			if has(h, "latency") {
				s.WAN.Latency = num(h, "latency")
			}
			s.WAN.Drops = num(h, "drops")
		}
	}

	byMAC := map[string]string{}
	var uplinks []uplinkRef
	for _, d := range devices {
		dev := Device{
			ID:      str(d, "_id"),
			Name:    str(d, "name", "model"),
			Model:   str(d, "model"),
			Type:    deviceType(str(d, "type")),
			MAC:     str(d, "mac"),
			IP:      str(d, "ip"),
			Version: str(d, "version"),
			Online:  num(d, "state") == 1,
			Uptime:  int64(num(d, "uptime")),
			CPU:     num(obj(d, "system-stats"), "cpu"),
			Mem:     num(obj(d, "system-stats"), "mem"),
			Clients: int(num(d, "num_sta", "user-num_sta")),
		}
		if boolean(d, "upgradable") {
			dev.Upgrade = firstOr(str(d, "upgrade_to_firmware"), "available")
			s.Counts.Updates++
		}
		for _, p := range list(d, "port_table") {
			port := Port{
				Idx: int(num(p, "port_idx")), Name: str(p, "name"),
				Up: boolean(p, "up"), Speed: int(num(p, "speed")), Duplex: boolean(p, "full_duplex"),
				SFP:    str(p, "media") == "SFP+" || str(p, "media") == "SFP" || boolean(p, "sfp_found"),
				Uplink: boolean(p, "is_uplink"),
				RxBps:  num(p, "rx_bytes-r") * 8, TxBps: num(p, "tx_bytes-r") * 8,
				Errors:  num(p, "rx_errors") + num(p, "tx_errors"),
				Dropped: num(p, "rx_dropped") + num(p, "tx_dropped"),
			}
			// Some switches (the Lite and Flex models among them) report only
			// byte counters, not rates: work the rate out between two polls.
			if !has(p, "rx_bytes-r") && has(p, "rx_bytes") {
				port.RxBps, port.TxBps = col.counterRate(str(d, "mac")+"#"+itoa(port.Idx), now, num(p, "rx_bytes"), num(p, "tx_bytes"))
			}
			if boolean(p, "poe_enable") || str(p, "poe_mode") == "auto" {
				port.PoE = num(p, "poe_power")
			}
			dev.PoEUsed += port.PoE
			dev.Ports = append(dev.Ports, port)
		}
		dev.PoEBudget = num(d, "total_max_power")
		dev.Radios, dev.SSIDs = radios(d)
		if up := obj(d, "uplink"); str(up, "uplink_mac") != "" {
			uplinks = append(uplinks, uplinkRef{dev: str(d, "_id"), name: dev.Name, mac: dev.MAC, to: str(up, "uplink_mac"), port: int(num(up, "uplink_remote_port"))})
		}
		// The U-LTE family reports type "uap" on some versions, so go by model.
		// Other devices can carry lte_* fields too; they only count when no
		// device is an LTE model.
		if dev.Type == "lte" || deviceType(dev.Model) == "lte" {
			dev.Type = "lte"
			lteDev = d
		} else if lteGuess == nil && hasPrefixKey(d, "lte_connected") {
			lteGuess = d
		}
		if dev.Type == "gateway" {
			gateway = d
			if up := obj(d, "uplink"); num(up, "speedtest_lastrun") > 0 && num(up, "xput_down") > 0 {
				col.uplinkTest = &SpeedTest{Time: int64(num(up, "speedtest_lastrun")) * 1000, Down: num(up, "xput_down"), Up: num(up, "xput_up"), Latency: num(up, "speedtest_ping")}
			}
			col.gwMAC = dev.MAC
			s.Gateway.Name = firstOr(dev.Name, s.Gateway.Name)
			s.Gateway.Model = dev.Model
			s.Gateway.Uptime = dev.Uptime
			if s.Gateway.CPU < 0 {
				s.Gateway.CPU, s.Gateway.Mem = dev.CPU, dev.Mem
			}
			s.Gateway.Temp = temperature(d)
			if s.WAN.Uptime == 0 {
				s.WAN.Uptime = dev.Uptime
			}
			for _, w := range []string{"wan1", "wan2"} {
				switch v6 := obj(d, w)["ipv6"].(type) {
				case []any:
					s.WAN.IPv6 = s.WAN.IPv6 || len(v6) > 0
				case string:
					s.WAN.IPv6 = s.WAN.IPv6 || v6 != ""
				}
			}
		}
		byMAC[dev.MAC] = dev.Name
		s.Devices = append(s.Devices, dev)
		s.Counts.Devices++
		if dev.Online {
			s.Counts.DevicesOnline++
		}
	}
	if lteDev == nil {
		lteDev = lteGuess
	}
	sortDevices(s.Devices)
	s.WAN.Links, s.WAN.LTE = wanLinks(gateway, lteDev, wanStats, s.WAN)
	logShapeOnce.Do(func() { logShape(gateway, lteDev, wanStats, devices, health) })

	netByID := map[string]Network{}
	netByVLAN := map[int]string{}
	for _, n := range nets {
		if p := str(n, "purpose"); p == "wan" || p == "vpn-client" || p == "remote-user-vpn" || p == "site-vpn" {
			continue
		}
		vlan := int(num(n, "vlan"))
		if !boolean(n, "vlan_enabled") && vlan == 0 {
			vlan = 1
		}
		netByID[str(n, "_id")] = Network{Name: str(n, "name"), VLAN: vlan, Purpose: str(n, "purpose"), Subnet: str(n, "ip_subnet")}
		if _, ok := netByVLAN[vlan]; !ok {
			netByVLAN[vlan] = str(n, "name")
		}
	}

	counts := map[string]*Network{}
	for _, n := range netByID { // every network shows, also without clients
		if counts[n.Name] == nil {
			nn := n
			counts[n.Name] = &nn
		}
	}
	devIdx := map[string]int{}
	for i, d := range s.Devices {
		devIdx[d.MAC] = i
	}
	addPeer := func(swMAC string, port int, peer PortPeer) {
		i, ok := devIdx[swMAC]
		if !ok || port <= 0 {
			return
		}
		for j := range s.Devices[i].Ports {
			if s.Devices[i].Ports[j].Idx == port {
				s.Devices[i].Ports[j].Peers = append(s.Devices[i].Ports[j].Peers, peer)
			}
		}
	}
	for _, u := range uplinks {
		addPeer(u.to, u.port, PortPeer{Name: u.name, MAC: u.mac, Kind: "device", ID: u.dev})
		if i, ok := devIdx[u.to]; ok {
			for k := range s.Devices {
				if s.Devices[k].ID == u.dev {
					s.Devices[k].UplinkID = s.Devices[i].ID
					s.Devices[k].Uplink = s.Devices[i].Name
					if u.port > 0 {
						s.Devices[k].Uplink += " · port " + itoa(u.port)
					}
				}
			}
		}
	}
	// Wired clients that have a switch port to themselves: that port's counters
	// are theirs, for consoles that report no rates per wired client.
	perPort := map[string]int{}
	portKey := func(c map[string]any) string { return str(c, "sw_mac") + "#" + itoa(int(num(c, "sw_port"))) }
	for _, c := range clients {
		if boolean(c, "is_wired") {
			perPort[portKey(c)]++
		}
	}
	ownPort := func(c map[string]any) *Port {
		i, ok := devIdx[str(c, "sw_mac")]
		if !ok || perPort[portKey(c)] != 1 {
			return nil
		}
		for j := range s.Devices[i].Ports {
			p := &s.Devices[i].Ports[j]
			if p.Idx != int(num(c, "sw_port")) || p.Uplink {
				continue
			}
			for _, x := range p.Peers {
				if x.Kind == "device" {
					return nil
				}
			}
			return p
		}
		return nil
	}
	for _, c := range clients {
		wired := boolean(c, "is_wired")
		var port *Port
		if wired {
			port = ownPort(c)
		}
		rx, tx, total := clientTraffic(c, wired, port)
		cl := Client{
			Name:     firstOr(str(c, "name", "hostname", "display_name"), str(c, "oui"), str(c, "mac")),
			MAC:      str(c, "mac"),
			IP:       str(c, "ip", "last_ip"),
			Wired:    wired,
			Uptime:   int64(num(c, "uptime")),
			RxBps:    rx,
			TxBps:    tx,
			Bytes24h: total,
		}
		if n, ok := netByID[str(c, "network_id")]; ok {
			cl.Network, cl.VLAN = n.Name, n.VLAN
		} else {
			cl.Network = str(c, "network")
			cl.VLAN = int(num(c, "vlan"))
		}
		if cl.Network == "" && cl.VLAN > 0 {
			cl.Network = netByVLAN[cl.VLAN]
		}
		if wired {
			speed := ""
			if r := num(c, "wired_rate_mbps"); r > 0 {
				speed = linkSpeed(int(r))
			}
			port := ""
			if p := num(c, "sw_port"); p > 0 {
				port = "port " + itoa(int(p))
			}
			cl.Via = join(firstOr(byMAC[str(c, "sw_mac")], "Wired"), port, speed)
			cl.Port = int(num(c, "sw_port"))
			if i, ok := devIdx[str(c, "sw_mac")]; ok {
				cl.DeviceID = s.Devices[i].ID
			}
			addPeer(str(c, "sw_mac"), cl.Port, PortPeer{Name: cl.Name, MAC: cl.MAC, Kind: "client"})
			s.Counts.Wired++
		} else {
			cl.Signal = int(num(c, "signal", "rssi"))
			cl.Via = join(firstOr(byMAC[str(c, "ap_mac")], str(c, "essid")), band(str(c, "radio")), wifiGen(str(c, "radio_proto")))
			cl.Band = band(str(c, "radio"))
			if i, ok := devIdx[str(c, "ap_mac")]; ok {
				cl.DeviceID = s.Devices[i].ID
			}
			s.Counts.Wifi++
		}
		s.Clients = append(s.Clients, cl)
		key := cl.Network
		if counts[key] == nil {
			counts[key] = &Network{Name: cl.Network, VLAN: cl.VLAN}
		}
		n := counts[key]
		n.Clients++
		if wired {
			n.Wired++
		} else {
			n.Wifi++
		}
		n.RxBps += cl.RxBps
		n.TxBps += cl.TxBps
		n.Bytes += cl.Bytes24h
	}
	s.Counts.Clients = len(s.Clients)
	if s.Counts.Known < s.Counts.Clients {
		s.Counts.Known = s.Counts.Clients
	}
	sort.Slice(s.Clients, func(i, j int) bool { return s.Clients[i].Bytes24h > s.Clients[j].Bytes24h })
	for _, n := range counts {
		s.Networks = append(s.Networks, *n)
	}
	sort.Slice(s.Networks, func(i, j int) bool {
		if s.Networks[i].VLAN != s.Networks[j].VLAN {
			return s.Networks[i].VLAN < s.Networks[j].VLAN
		}
		return s.Networks[i].Name < s.Networks[j].Name
	})
}

// clientTraffic returns a client's download and upload (bits/s) and its bytes
// this session. The console counts from its own side, so its tx is the
// client's download. Wired clients have their own "wired-" fields; without
// rates there, the switch port stands in when the client is alone on it.
func clientTraffic(c map[string]any, wired bool, port *Port) (rx, tx, total float64) {
	if !wired {
		return num(c, "tx_bytes-r") * 8, num(c, "rx_bytes-r") * 8, num(c, "tx_bytes") + num(c, "rx_bytes")
	}
	rx, tx = num(c, "wired-tx_bytes-r", "tx_bytes-r")*8, num(c, "wired-rx_bytes-r", "rx_bytes-r")*8
	if rx+tx == 0 && port != nil {
		rx, tx = port.TxBps, port.RxBps
	}
	return rx, tx, num(c, "wired-tx_bytes", "tx_bytes") + num(c, "wired-rx_bytes", "rx_bytes")
}

type uplinkRef struct {
	dev, name, mac, to string
	port               int
}

// radios reads an access point's bands and SSIDs.
func radios(d map[string]any) ([]Radio, []SSID) {
	width := map[string]string{}
	for _, r := range list(d, "radio_table") {
		if w := str(r, "ht"); w != "" {
			width[str(r, "radio")] = w
		}
	}
	var rs []Radio
	for _, r := range list(d, "radio_table_stats") {
		code := str(r, "radio")
		rad := Radio{
			Band: band(code), Channel: int(num(r, "channel")), Width: width[code],
			Utilisation: num(r, "cu_total"), TxPower: num(r, "tx_power"),
			Clients: int(num(r, "num_sta", "user-num_sta")), Satisfaction: -1,
		}
		if rad.Band == "" {
			rad.Band = code
		}
		if has(r, "satisfaction") && num(r, "satisfaction") >= 0 {
			rad.Satisfaction = num(r, "satisfaction")
		}
		rs = append(rs, rad)
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].Band < rs[j].Band })
	agg := map[string]*SSID{}
	var order []string
	for _, v := range list(d, "vap_table") {
		name := str(v, "essid")
		if name == "" {
			continue
		}
		key := name + "|" + band(str(v, "radio"))
		if agg[key] == nil {
			agg[key] = &SSID{Name: name, Band: band(str(v, "radio"))}
			order = append(order, key)
		}
		agg[key].Clients += int(num(v, "num_sta"))
	}
	var ss []SSID
	for _, k := range order {
		ss = append(ss, *agg[k])
	}
	sort.SliceStable(ss, func(i, j int) bool {
		if ss[i].Name != ss[j].Name {
			return ss[i].Name < ss[j].Name
		}
		return ss[i].Band < ss[j].Band
	})
	return rs, ss
}

func (col *Collector) pollSlow(ctx context.Context) {
	now := time.Now()
	src := map[string]string{}
	var srcMu sync.Mutex
	set := func(k, v string) { srcMu.Lock(); src[k] = v; srcMu.Unlock() }
	var wg sync.WaitGroup
	wg.Add(4)

	go func() { // traffic identification by category
		defer wg.Done()
		if apps, err := col.trafficV2(ctx, now); err == nil && len(apps) > 0 {
			col.slow.apps = apps
			set("apps", "ok")
			return
		}
		data, err := col.c.Legacy(ctx, "stat/sitedpi", map[string]any{"type": "by_cat"})
		set("apps", status(err))
		if err != nil || len(data) == 0 {
			if err == nil {
				set("apps", "no data: turn on Traffic Identification")
			}
			return
		}
		agg := map[string]float64{}
		for _, c := range list(data[0], "by_cat") {
			name, ok := dpiCategories[int(num(c, "cat"))]
			if !ok {
				name = "Category " + itoa(int(num(c, "cat")))
			}
			agg[name] += num(c, "rx_bytes") + num(c, "tx_bytes")
		}
		apps := make([]App, 0, len(agg))
		for n, b := range agg {
			apps = append(apps, App{Name: n, Bytes: b})
		}
		sort.Slice(apps, func(i, j int) bool { return apps[i].Bytes > apps[j].Bytes })
		if len(apps) > 8 {
			apps = apps[:8]
		}
		col.slow.apps = apps
	}()

	go func() { // speed tests, last 7 days
		defer wg.Done()
		data, err := col.c.Legacy(ctx, "stat/report/archive.speedtest", map[string]any{
			"attrs": []string{"xput_download", "xput_upload", "latency", "time"},
			"start": now.Add(-7 * 24 * time.Hour).UnixMilli(), "end": now.UnixMilli(),
		})
		set("speedtests", status(err))
		if err != nil {
			return
		}
		tests := make([]SpeedTest, 0, len(data))
		for _, d := range data {
			tests = append(tests, SpeedTest{Time: int64(num(d, "time")), Down: num(d, "xput_download"), Up: num(d, "xput_upload"), Latency: num(d, "latency")})
		}
		sort.Slice(tests, func(i, j int) bool { return tests[i].Time < tests[j].Time })
		col.slow.tests = tests
	}()

	go func() { // IDS/IPS
		defer wg.Done()
		data, err := col.c.Legacy(ctx, "stat/ips/event", map[string]any{
			"start": now.Add(-7 * 24 * time.Hour).UnixMilli(), "end": now.UnixMilli(), "_limit": 10000,
		})
		if err != nil { // Network 9+: threats live in the system log
			alerts, total, err2 := col.threatsFromLog(ctx, now)
			set("alerts", status(err2))
			if err2 == nil {
				col.slow.alerts = alerts
				col.slow.threats.Count7d = total
				col.slow.threats.TopCountry = topCountry(alerts)
			}
			return
		}
		set("alerts", "ok")
		countries := map[string]int{}
		alerts := make([]Alert, 0, len(data))
		for _, d := range data {
			a := Alert{
				Time:      int64(num(d, "timestamp", "time")),
				Signature: str(d, "inner_alert_signature", "msg"),
				Source:    str(d, "src_ip"),
				Country:   str(d, "src_ip_country", "srcipCountry"),
				Dest:      str(d, "dest_ip"),
				Action:    strings.Title(firstOr(str(d, "inner_alert_action"), "logged")), //nolint:staticcheck
			}
			switch int(num(d, "inner_alert_severity")) {
			case 1:
				a.Severity = "High"
			case 2:
				a.Severity = "Medium"
			default:
				a.Severity = "Low"
			}
			if a.Time > 0 && a.Time < 1e12 {
				a.Time *= 1000
			}
			if a.Country != "" {
				countries[a.Country]++
			}
			alerts = append(alerts, a)
		}
		sort.Slice(alerts, func(i, j int) bool { return alerts[i].Time > alerts[j].Time })
		top, topN := "", 0
		for c, n := range countries {
			if n > topN {
				top, topN = c, n
			}
		}
		col.slow.threats = Threats{Count7d: len(alerts), TopCountry: top}
		if len(alerts) > 50 {
			alerts = alerts[:50]
		}
		col.slow.alerts = alerts
	}()

	go func() { // events
		defer wg.Done()
		ev, err := col.events(ctx, now)
		set("events", status(err))
		if err == nil {
			col.slow.events = ev
		}
	}()
	wg.Wait()

	// The system log, for firewall blocks and per-client events.
	if err := col.refreshLog(ctx, now); err != nil {
		set("blocks", status(err))
	} else {
		b := col.blocks(now)
		col.slow.blocks = &b
		set("blocks", "ok")
	}

	// AdGuard Home / aa, when configured.
	if col.cfg.AdGuardURL != "" {
		if d, err := col.pollAdGuard(ctx); err != nil {
			set("dns", status(err))
		} else {
			col.slow.dns = d
			set("dns", "ok")
		}
	}

	// IPS mode from the site settings (read-only).
	if set, err := col.c.Legacy(ctx, "get/setting/ips", nil); err == nil && len(set) > 0 {
		mode := str(set[0], "ips_mode")
		col.slow.threats.Mode = map[string]string{"ips": "Prevention", "ids": "Detection", "ipsInline": "Prevention", "disabled": "Off"}[mode]
		if col.slow.threats.Mode == "" {
			col.slow.threats.Mode = mode
		}
	}
	col.slow.sources = src
}

// events tries the older stat/event endpoint, then the newer system log.
func (col *Collector) events(ctx context.Context, now time.Time) ([]Event, error) {
	data, err := col.c.Legacy(ctx, "stat/event?_limit=30&within=48", nil)
	if err == nil && len(data) > 0 {
		out := make([]Event, 0, len(data))
		for _, d := range data {
			key := str(d, "key")
			out = append(out, Event{Time: int64(num(d, "time")), Message: str(d, "msg"), Category: eventCategory(key), Level: eventLevel(key)})
		}
		return out, nil
	}
	raw, err2 := col.c.V2(ctx, "system-log/all", map[string]any{
		"timestampFrom": now.Add(-48 * time.Hour).UnixMilli(), "timestampTo": now.UnixMilli(),
		"pageSize": 30, "pageNumber": 0,
	})
	if err2 != nil {
		if err != nil {
			return nil, err
		}
		return nil, err2
	}
	var page struct {
		Data []map[string]any `json:"data"`
	}
	if json.Unmarshal(raw, &page) != nil {
		return nil, err
	}
	out := make([]Event, 0, len(page.Data))
	if len(page.Data) > 0 {
		logSampleOnce.Do(func() {
			keys := make([]string, 0, len(page.Data[0]))
			for k, v := range page.Data[0] {
				if m, ok := v.(map[string]any); ok {
					sub := make([]string, 0, len(m))
					for sk := range m {
						sub = append(sub, sk)
					}
					sort.Strings(sub)
					k += "{" + strings.Join(sub, ",") + "}"
				}
				keys = append(keys, k)
			}
			sort.Strings(keys)
			log.Printf("system log: entries have fields %s", strings.Join(keys, ", "))
		})
	}
	for _, d := range page.Data {
		key := str(d, "key", "type")
		cat := str(d, "category")
		if cat != "" {
			cat = humanize(cat)
		}
		out = append(out, Event{
			Time:     int64(num(d, "timestamp", "time")),
			Message:  systemLogMessage(d, key),
			Category: firstOr(cat, eventCategory(key)),
			Level:    levelFromSeverity(str(d, "severity"), key),
		})
	}
	return out, nil
}

// prefillHistory loads the last 24 h of WAN traffic from the console's
// 5-minute reports, so the chart isn't empty after a restart.
func (col *Collector) prefillHistory(ctx context.Context) {
	now := time.Now()
	body := func(attrs ...string) map[string]any {
		return map[string]any{"attrs": append([]string{"time"}, attrs...), "start": now.Add(-historyWindow).UnixMilli(), "end": now.UnixMilli()}
	}
	// Console versions differ in which report holds WAN bytes; try each.
	tries := []struct {
		path string
		body map[string]any
	}{
		{"stat/report/5minutes.site", body("wan-rx_bytes", "wan-tx_bytes")},
		{"stat/report/5minutes.gw", body("wan-rx_bytes", "wan-tx_bytes")},
	}
	if col.gwMAC != "" {
		b := body("wan-rx_bytes", "wan-tx_bytes")
		b["mac"] = col.gwMAC
		tries = append(tries, struct {
			path string
			body map[string]any
		}{"stat/report/5minutes.gw", b})
	}
	var data []map[string]any
	for _, t := range tries {
		d, err := col.c.Legacy(ctx, t.path, t.body)
		n := 0
		for _, row := range d {
			if num(row, "wan-rx_bytes") > 0 {
				n++
			}
		}
		log.Printf("history: %s → %d rows, %d with WAN bytes (err: %v)", t.path, len(d), n, err)
		if n > 0 {
			data = d
			break
		}
	}
	// Keep what was recorded live; add the console's 5-minute points before it.
	var older []history.Minute
	for _, d := range data {
		if !has(d, "wan-rx_bytes") {
			continue
		}
		rx, tx := num(d, "wan-rx_bytes")*8/300, num(d, "wan-tx_bytes")*8/300
		older = append(older, history.Minute{T: int64(num(d, "time")) / 1000 / 60 * 60, Rx: rx, Tx: tx, RxMax: rx, TxMax: tx})
	}
	n := 0
	if col.hist != nil {
		n = col.hist.AddMinutes(older)
	}
	log.Printf("history: loaded %d five-minute points from the console", n)
}

// ---------- Integration API (API key only) ----------

type iSite struct {
	ID                string `json:"id"`
	InternalReference string `json:"internalReference"`
	Name              string `json:"name"`
}

type iDevice struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Model             string   `json:"model"`
	MAC               string   `json:"macAddress"`
	IP                string   `json:"ipAddress"`
	State             string   `json:"state"`
	Features          []string `json:"features"`
	FirmwareVersion   string   `json:"firmwareVersion"`
	FirmwareUpdatable bool     `json:"firmwareUpdatable"`
}

type iStats struct {
	UptimeSec float64 `json:"uptimeSec"`
	CPU       float64 `json:"cpuUtilizationPct"`
	Mem       float64 `json:"memoryUtilizationPct"`
	Uplink    struct {
		Tx float64 `json:"txRateBps"`
		Rx float64 `json:"rxRateBps"`
	} `json:"uplink"`
}

type iClient struct {
	Type     string `json:"type"`
	Name     string `json:"name"`
	IP       string `json:"ipAddress"`
	MAC      string `json:"macAddress"`
	Uplink   string `json:"uplinkDeviceId"`
	Connects string `json:"connectedAt"`
}

func (col *Collector) pollIntegration(ctx context.Context, s *Snapshot) {
	if col.siteID == "" {
		sites, err := unifi.All[iSite](ctx, col.c, "sites")
		if err != nil {
			setSource(s, "overview", err)
			return
		}
		for _, st := range sites {
			if st.InternalReference == col.cfg.Site || col.siteID == "" {
				col.siteID = st.ID
			}
		}
	}
	base := "sites/" + col.siteID

	devs, err := unifi.All[iDevice](ctx, col.c, base+"/devices")
	setSource(s, "devices", err)
	byID := map[string]string{}
	for _, d := range devs {
		var detail iDevice
		if col.c.Integration(ctx, base+"/devices/"+d.ID, &detail) == nil {
			d.FirmwareVersion, d.FirmwareUpdatable = detail.FirmwareVersion, detail.FirmwareUpdatable
		}
		var st iStats
		_ = col.c.Integration(ctx, base+"/devices/"+d.ID+"/statistics/latest", &st)
		dev := Device{
			ID: d.ID, Name: firstOr(d.Name, d.Model), Model: d.Model, MAC: d.MAC, IP: d.IP,
			Version: d.FirmwareVersion, Online: d.State == "ONLINE",
			Uptime: int64(st.UptimeSec), CPU: st.CPU, Mem: st.Mem, Type: "other",
		}
		if deviceType(d.Model) == "lte" {
			dev.Type = "lte"
		}
		if isGatewayModel(d.Model) || (d.IP != "" && strings.Contains(col.cfg.Host, "//"+d.IP)) {
			dev.Type = "gateway"
		}
		for _, f := range d.Features {
			switch f {
			case "gateway":
				dev.Type = "gateway"
			case "switching":
				if dev.Type == "other" {
					dev.Type = "switch"
				}
			case "accessPoint":
				if dev.Type == "other" {
					dev.Type = "ap"
				}
			}
		}
		if d.FirmwareUpdatable {
			dev.Upgrade = "available"
			s.Counts.Updates++
		}
		if dev.Type == "gateway" {
			s.Gateway = Gateway{Name: dev.Name, Model: dev.Model, Version: dev.Version, CPU: st.CPU, Mem: st.Mem, Temp: -1, Uptime: dev.Uptime}
			s.WAN.Status = map[bool]string{true: "ok", false: "down"}[dev.Online]
			s.WAN.Uptime = dev.Uptime
			// The gateway's uplink is the WAN: it receives downloads, sends uploads.
			s.WAN.RxBps, s.WAN.TxBps, s.WAN.HasRates = st.Uplink.Rx, st.Uplink.Tx, st.Uplink.Rx+st.Uplink.Tx > 0
		}
		byID[d.ID] = dev.Name
		s.Devices = append(s.Devices, dev)
		s.Counts.Devices++
		if dev.Online {
			s.Counts.DevicesOnline++
		}
	}
	sortDevices(s.Devices)
	setSource(s, "overview", err)

	cls, err := unifi.All[iClient](ctx, col.c, base+"/clients")
	setSource(s, "clients", err)
	for _, c := range cls {
		cl := Client{Name: firstOr(c.Name, c.MAC), MAC: c.MAC, IP: c.IP, Wired: c.Type == "WIRED", Via: byID[c.Uplink]}
		if t, err := time.Parse(time.RFC3339, c.Connects); err == nil {
			cl.Uptime = int64(time.Since(t).Seconds())
		}
		if cl.Wired {
			s.Counts.Wired++
		} else if c.Type == "WIRELESS" {
			s.Counts.Wifi++
		}
		s.Clients = append(s.Clients, cl)
	}
	s.Counts.Clients, s.Counts.Known = len(s.Clients), len(s.Clients)
}

// ---------- helpers ----------

func setSource(s *Snapshot, k string, err error) {
	if prev, ok := s.Sources[k]; ok && prev != "ok" && err == nil {
		return
	}
	s.Sources[k] = status(err)
}

func status(err error) string {
	if err != nil {
		return err.Error()
	}
	return "ok"
}

func firstOr(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func itoa(i int) string { return strconv.Itoa(i) }

func fmtInt(i int) string { return strconv.Itoa(i) }

func linkSpeed(mbps int) string {
	switch {
	case mbps >= 1000 && mbps%1000 == 0:
		return fmtInt(mbps/1000) + " GbE"
	case mbps == 2500:
		return "2.5 GbE"
	case mbps >= 1000:
		return fmtInt(mbps/1000) + " GbE"
	}
	return fmtInt(mbps) + " Mbps"
}

func temperature(d map[string]any) float64 {
	for _, t := range list(d, "temperatures") {
		if n := strings.ToLower(str(t, "name")); n == "cpu" || n == "local" || n == "board" {
			return num(t, "value")
		}
	}
	if ts := list(d, "temperatures"); len(ts) > 0 {
		return num(ts[0], "value")
	}
	if has(d, "general_temperature") {
		return num(d, "general_temperature")
	}
	return -1
}

func sortDevices(ds []Device) {
	rank := map[string]int{"gateway": 0, "switch": 1, "ap": 2, "other": 3}
	sort.SliceStable(ds, func(i, j int) bool {
		if rank[ds[i].Type] != rank[ds[j].Type] {
			return rank[ds[i].Type] < rank[ds[j].Type]
		}
		return ds[i].Name < ds[j].Name
	})
}

// systemLogMessage builds a readable line from a system-log entry. Newer
// Network versions send a template ("Blocked {CLIENT} …") plus parameters;
// older ones a plain message. Failing both, the key is made readable.
func systemLogMessage(d map[string]any, key string) string {
	params := obj(d, "parameters")
	fill := func(tpl string) string {
		if tpl == "" {
			return ""
		}
		return placeholder.ReplaceAllStringFunc(tpl, func(m string) string {
			name := strings.Trim(m, "{}")
			switch v := params[name].(type) {
			case map[string]any:
				if s := str(v, "name", "hostname", "display_name", "ip", "value", "id"); s != "" {
					return s
				}
			case string:
				return v
			case float64:
				return strconv.FormatFloat(v, 'f', -1, 64)
			}
			return strings.ToLower(humanize(name))
		})
	}
	for _, k := range []string{"message_raw", "message", "msg", "title_raw", "title"} {
		if t := fill(str(d, k)); t != "" && t != key {
			return t
		}
	}
	return humanize(key)
}

var logSampleOnce sync.Once

var placeholder = regexp.MustCompile(`\{[A-Za-z0-9_]+\}`)

// humanize turns "TRAFFIC_BLOCKED_KNOWN_SOURCE" into "Traffic blocked known source".
func humanize(k string) string {
	k = strings.TrimPrefix(k, "EVT_")
	k = strings.ToLower(strings.ReplaceAll(k, "_", " "))
	if k == "" {
		return k
	}
	return strings.ToUpper(k[:1]) + k[1:]
}

// ---------- Network 9+ sources ----------

// trafficV2 reads per-application totals for the last 24 h from v2/traffic
// and adds them up per category.
func (col *Collector) trafficV2(ctx context.Context, now time.Time) ([]App, error) {
	q := "traffic?start=" + strconv.FormatInt(now.Add(-24*time.Hour).UnixMilli(), 10) + "&end=" + strconv.FormatInt(now.UnixMilli(), 10) + "&includeUnidentified=true"
	raw, err := col.c.V2(ctx, q, nil)
	if err != nil {
		return nil, err
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	agg := map[string]float64{}
	for _, a := range list(body, "total_usage_by_app") {
		name := ""
		switch c := a["category"].(type) {
		case float64:
			name = dpiCategories[int(c)]
			if name == "" {
				name = "Category " + strconv.Itoa(int(c))
			}
		case string:
			name = humanize(c)
		case map[string]any:
			name = str(c, "name", "id")
		}
		if name == "" {
			name = "Unidentified"
		}
		b := num(a, "total_bytes")
		if !has(a, "total_bytes") {
			b = num(a, "bytes_received") + num(a, "bytes_transmitted")
		}
		agg[name] += b
	}
	apps := make([]App, 0, len(agg))
	for n, b := range agg {
		if b > 0 {
			apps = append(apps, App{Name: n, Bytes: b})
		}
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].Bytes > apps[j].Bytes })
	if len(apps) > 8 {
		apps = apps[:8]
	}
	return apps, nil
}

// threatsFromLog collects IDS/IPS detections of the last 7 days from the
// system log: first its threat-alert list, else the threat entries of all.
func (col *Collector) threatsFromLog(ctx context.Context, now time.Time) ([]Alert, int, error) {
	var rows []map[string]any
	var firstErr error
	for _, src := range []string{"system-log/threat-alert", "system-log/all"} {
		for page := 0; page < 20; page++ {
			raw, err := col.c.V2(ctx, src, map[string]any{
				"timestampFrom": now.Add(-7 * 24 * time.Hour).UnixMilli(), "timestampTo": now.UnixMilli(),
				"pageSize": 100, "pageNumber": page,
			})
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				break
			}
			var p struct {
				Data []map[string]any `json:"data"`
			}
			if json.Unmarshal(raw, &p) != nil || len(p.Data) == 0 {
				break
			}
			for _, d := range p.Data {
				k := strings.ToUpper(str(d, "key"))
				if src == "system-log/threat-alert" || strings.Contains(k, "THREAT") || strings.Contains(k, "IPS_") || strings.Contains(k, "IDS_") {
					rows = append(rows, d)
				}
			}
			if len(p.Data) < 100 {
				break
			}
		}
		if len(rows) > 0 {
			break
		}
	}
	if len(rows) == 0 && firstErr != nil {
		return nil, 0, firstErr
	}
	alerts := make([]Alert, 0, len(rows))
	for _, d := range rows {
		params := obj(d, "parameters")
		pick := func(keys ...string) string {
			for _, k := range keys {
				switch v := params[k].(type) {
				case map[string]any:
					if s := str(v, "ip", "name", "value", "id"); s != "" {
						return s
					}
				case string:
					if v != "" {
						return v
					}
				}
			}
			return ""
		}
		msg := systemLogMessage(d, str(d, "key"))
		a := Alert{
			Time:      int64(num(d, "timestamp", "time")),
			Signature: firstOr(pick("SIGNATURE", "THREAT", "THREAT_NAME", "RULE", "SIGNATURE_NAME"), threatLabel(d), msg),
			Source:    pick("SRC_IP", "SOURCE_IP", "SOURCE", "SRC", "ATTACKER", "CLIENT"),
			Country:   pick("SRC_COUNTRY", "COUNTRY", "SOURCE_COUNTRY", "COUNTRY_CODE"),
			Dest:      pick("DST_IP", "DESTINATION_IP", "DESTINATION", "DST", "TARGET", "DEVICE"),
			Action:    pick("ACTION"),
		}
		if a.Action == "" {
			a.Action = "Detected"
			if strings.Contains(strings.ToUpper(str(d, "key")+" "+msg), "BLOCK") {
				a.Action = "Blocked"
			}
		}
		switch strings.ToUpper(str(d, "severity")) {
		case "HIGH", "VERY_HIGH", "CRITICAL":
			a.Severity = "High"
		case "MEDIUM":
			a.Severity = "Medium"
		default:
			a.Severity = "Low"
		}
		alerts = append(alerts, a)
	}
	sort.Slice(alerts, func(i, j int) bool { return alerts[i].Time > alerts[j].Time })
	total := len(alerts)
	if len(alerts) > 50 {
		alerts = alerts[:50]
	}
	return alerts, total, nil
}

// threatLabel names a detection when the log gives no signature:
// "Threat detected · Intrusion prevention".
func threatLabel(d map[string]any) string {
	title := str(d, "title_raw", "title")
	sub := strings.TrimPrefix(strings.ToUpper(str(d, "subcategory")), "SECURITY_")
	if title == "" && sub == "" {
		return ""
	}
	parts := []string{}
	if title != "" {
		parts = append(parts, humanize(strings.ReplaceAll(strings.ToUpper(title), " ", "_")))
	}
	if sub != "" {
		parts = append(parts, humanize(sub))
	}
	return strings.Join(parts, " · ")
}

func topCountry(alerts []Alert) string {
	n := map[string]int{}
	top, best := "", 0
	for _, a := range alerts {
		if a.Country == "" {
			continue
		}
		n[a.Country]++
		if n[a.Country] > best {
			top, best = a.Country, n[a.Country]
		}
	}
	return top
}

// ---------- multi-WAN and LTE ----------

var logShapeOnce sync.Once

func hasPrefixKey(m map[string]any, prefix string) bool {
	for k := range m {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

// wanLinks lists every internet connection the console reports. Field names
// differ between UniFi OS versions, so several are tried for each value.
func wanLinks(gw, lte map[string]any, stats map[string]map[string]any, w WAN) ([]Link, *LTE) {
	var links []Link
	used := map[string]bool{}
	activeIf := ""
	if gw != nil {
		activeIf = str(obj(gw, "uplink"), "ifname", "name", "comment")
	}
	for i := 1; i <= 4 && gw != nil; i++ {
		key := "wan" + strconv.Itoa(i)
		wm, ok := gw[key].(map[string]any)
		if !ok || len(wm) == 0 {
			continue
		}
		name := "WAN"
		if i > 1 {
			name = "WAN" + strconv.Itoa(i)
		}
		l := Link{
			Name: firstOr(str(wm, "display_name", "networkgroup_name"), name),
			Kind: "ethernet", Up: boolean(wm, "up"), IP: str(wm, "ip"),
			ISP: str(wm, "isp_name", "isp_organization"), Latency: -1, Availability: -1,
		}
		if strings.Contains(strings.ToLower(str(wm, "type", "name", "ifname")), "lte") {
			l.Kind = "lte"
		}
		ifn := str(wm, "ifname", "name")
		l.Active = boolean(wm, "is_uplink") || (activeIf != "" && (activeIf == ifn || strings.EqualFold(activeIf, name)))
		if has(wm, "latency") {
			l.Latency = num(wm, "latency")
		}
		if has(wm, "availability") {
			l.Availability = num(wm, "availability")
		}
		if st, ok := stats[strings.ToUpper(name)]; ok {
			used[strings.ToUpper(name)] = true
			if has(st, "latency_average") {
				l.Latency = num(st, "latency_average")
			}
			if has(st, "availability") {
				l.Availability = num(st, "availability")
			}
		}
		links = append(links, l)
	}
	if len(links) == 0 { // fall back to the single WAN from stat/health
		links = append(links, Link{Name: "WAN", Kind: "ethernet", Up: w.Status == "ok", Active: true, IP: w.IP, ISP: w.ISP, Latency: w.Latency, Availability: -1})
	}
	if len(links) == 1 && w.ISP != "" && links[0].ISP == "" {
		links[0].ISP = w.ISP
	}
	// Connections the console only reports in uptime_stats, such as the
	// UniFi LTE Backup ("WAN_LTE_FAILOVER").
	if _, ok := stats["WAN"]; ok && len(links) > 0 {
		used["WAN"] = true
	}
	var extra []string
	for name := range stats {
		if !used[name] {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)
	for _, name := range extra {
		st := stats[name]
		l := Link{Name: linkName(name), Kind: "ethernet", Latency: -1, Availability: -1}
		if strings.Contains(name, "LTE") || strings.Contains(name, "5G") {
			l.Kind = "lte"
		}
		if has(st, "latency_average") {
			l.Latency = num(st, "latency_average")
		}
		if has(st, "availability") {
			l.Availability = num(st, "availability")
		}
		// A failover link is monitored while on standby: it counts as up
		// when the console recently reached the internet over it.
		l.Up = l.Availability > 0 || l.Latency > 0
		l.Active = boolean(st, "active") || boolean(st, "is_active")
		merged := false
		for i := range links { // same LTE line already known from wanN: just add its stats
			if links[i].Kind == "lte" && l.Kind == "lte" && links[i].Latency < 0 {
				links[i].Latency, links[i].Availability = l.Latency, l.Availability
				merged = true
			}
		}
		if !merged {
			links = append(links, l)
		}
	}
	// A WAN with an internet uplink set to "WAN" that is up, while none is
	// marked active: the first one that is up carries the traffic.
	anyActive := false
	for _, l := range links {
		anyActive = anyActive || l.Active
	}
	if !anyActive {
		for i := range links {
			if links[i].Up {
				links[i].Active = true
				break
			}
		}
	}

	if lte == nil {
		return links, nil
	}
	info := &LTE{
		Name: str(lte, "name", "model"), Model: str(lte, "model"),
		Connected: boolean(lte, "lte_connected") || str(lte, "lte_state") == "connected",
		Active:    boolean(lte, "lte_failover") || boolean(lte, "lte_failover_active"),
		Operator:  str(lte, "lte_networkoperator", "lte_operator", "lte_operator_name", "lte_provider", "lte_isp"),
		Mode:      strings.ToUpper(str(lte, "lte_mode", "lte_rat", "lte_network_type", "lte_access_technology")),
		Band:      str(lte, "lte_band", "lte_bands", "lte_active_band"),
		IP:        str(lte, "lte_ip", "lte_wan_ip"),
		Bars:      -1,
		Has:       map[string]bool{},
	}
	read := func(name string, keys ...string) float64 {
		for _, k := range keys {
			if has(lte, k) {
				info.Has[name] = true
				return num(lte, k)
			}
		}
		return 0
	}
	info.RSSI = read("rssi", "lte_rssi")
	info.RSRP = read("rsrp", "lte_rsrp")
	info.RSRQ = read("rsrq", "lte_rsrq")
	info.SINR = read("sinr", "lte_sinr", "lte_snr")
	if has(lte, "lte_signal") || has(lte, "lte_signal_bars") {
		info.Bars = int(num(lte, "lte_signal", "lte_signal_bars"))
	}
	explicit := has(lte, "lte_connected") || has(lte, "lte_state")
	// Show the LTE line in the list of connections when the gateway didn't.
	hasLTE := false
	for i := range links {
		if links[i].Kind == "lte" {
			hasLTE = true
			links[i].ISP = firstOr(links[i].ISP, info.Operator)
			if info.Active {
				links[i].Active = true
			}
		}
	}
	_ = explicit
	// The U-LTE reports itself "not connected" while it idles on standby.
	// The gateway's monitor on the failover line knows better: if it
	// reaches the internet over LTE, the backup is connected.
	for _, l := range links {
		if l.Kind == "lte" && l.Up {
			info.Connected = true
		}
	}
	// Bars from RSRP when the device gives none (or an out-of-range value).
	if info.Has["rsrp"] && (info.Bars <= 0 || info.Bars > 5) {
		switch r := info.RSRP; {
		case r >= -80:
			info.Bars = 5
		case r >= -90:
			info.Bars = 4
		case r >= -100:
			info.Bars = 3
		case r >= -110:
			info.Bars = 2
		default:
			info.Bars = 1
		}
	}
	info.Band = bandName(info.Band)
	if !hasLTE {
		links = append(links, Link{Name: "LTE", Kind: "lte", Up: info.Connected, Active: info.Active, IP: info.IP, ISP: info.Operator, Latency: -1, Availability: -1})
	}
	if info.Active {
		for i := range links {
			if links[i].Kind != "lte" {
				links[i].Active = false
			}
		}
	}
	return links, info
}

// bandName turns "eutran-3" into "B3" and "nr5g-78" into "n78".
func bandName(b string) string {
	l := strings.ToLower(strings.TrimSpace(b))
	for _, p := range []string{"eutran-", "eutran", "lte-", "b"} {
		if strings.HasPrefix(l, p) {
			if n := strings.TrimPrefix(l, p); n != "" && strings.Trim(n, "0123456789") == "" {
				return "B" + n
			}
		}
	}
	for _, p := range []string{"nr5g-", "nr-", "n"} {
		if strings.HasPrefix(l, p) {
			if n := strings.TrimPrefix(l, p); n != "" && strings.Trim(n, "0123456789") == "" {
				return "n" + n
			}
		}
	}
	return b
}

// linkName turns "WAN_LTE_FAILOVER" into "LTE failover", "WAN2" stays.
func linkName(k string) string {
	if !strings.Contains(k, "_") {
		return k
	}
	n := humanize(strings.TrimPrefix(k, "WAN_"))
	for _, a := range []string{"Lte", "lte", "5g", "Wan", "wan"} {
		n = strings.ReplaceAll(n, a, strings.ToUpper(a))
	}
	return n
}

// logShape prints which fields the console uses for WANs and LTE, once,
// so unfamiliar firmware can be supported from a log line.
func logShape(gw, lte map[string]any, stats map[string]map[string]any, devices, health []map[string]any) {
	var ds []string
	for _, d := range devices {
		ds = append(ds, str(d, "type")+"/"+str(d, "model"))
	}
	log.Printf("shape: devices %s", strings.Join(ds, " "))
	for _, h := range health {
		var lteKeys []string
		for k := range h {
			if strings.Contains(strings.ToLower(k), "lte") || strings.Contains(strings.ToLower(k), "failover") || strings.Contains(strings.ToLower(k), "wan2") {
				lteKeys = append(lteKeys, k)
			}
		}
		sort.Strings(lteKeys)
		log.Printf("shape: health %s (lte/failover fields: %s)", str(h, "subsystem"), strings.Join(lteKeys, ","))
	}
	if gw != nil {
		var lk []string
		for k := range gw {
			if strings.Contains(strings.ToLower(k), "lte") || strings.Contains(strings.ToLower(k), "failover") {
				lk = append(lk, k)
			}
		}
		sort.Strings(lk)
		log.Printf("shape: gateway lte/failover fields: %s", strings.Join(lk, ","))
	}
	keys := func(m map[string]any, filter func(string) bool) string {
		var ks []string
		for k := range m {
			if filter == nil || filter(k) {
				ks = append(ks, k)
			}
		}
		sort.Strings(ks)
		return strings.Join(ks, ",")
	}
	if gw != nil {
		var parts []string
		for _, w := range []string{"wan1", "wan2", "wan3", "uplink"} {
			if m, ok := gw[w].(map[string]any); ok {
				parts = append(parts, w+"{"+keys(m, nil)+"}")
			}
		}
		log.Printf("shape: gateway %s", strings.Join(parts, " "))
	}
	var st []string
	for k := range stats {
		st = append(st, k)
	}
	sort.Strings(st)
	log.Printf("shape: uptime_stats for %s", strings.Join(st, ","))
	for name, m := range stats {
		log.Printf("shape: uptime_stats[%s] = %v", name, m)
	}
	if lte != nil {
		log.Printf("shape: LTE device type=%s model=%s fields %s", str(lte, "type"), str(lte, "model"), keys(lte, nil))
	} else {
		log.Printf("shape: no LTE device found in stat/device")
	}
}

// isGatewayModel recognises consoles and gateways by model name, for when
// the Integration API doesn't list a "gateway" feature.
func isGatewayModel(m string) bool {
	m = strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(m))
	for _, p := range []string{"UDM", "UDR", "UCG", "UXG", "USG", "UDW", "UX", "EFG", "DREAM", "CLOUDGATEWAY", "GATEWAY"} {
		if strings.HasPrefix(m, p) {
			return true
		}
	}
	return false
}

func eventCategory(key string) string {
	switch {
	case strings.HasPrefix(key, "EVT_IPS"):
		return "Threat management"
	case strings.HasPrefix(key, "EVT_WU"), strings.HasPrefix(key, "EVT_LU"), strings.HasPrefix(key, "EVT_WG"), strings.HasPrefix(key, "EVT_LG"):
		return "Client"
	case strings.HasPrefix(key, "EVT_GW"):
		return "Gateway"
	case strings.HasPrefix(key, "EVT_AP"), strings.HasPrefix(key, "EVT_SW"):
		return "Device"
	case strings.HasPrefix(key, "EVT_AD"):
		return "Admin"
	}
	return "System"
}

func eventLevel(key string) string {
	k := strings.ToLower(key)
	switch {
	case strings.Contains(k, "ips"), strings.Contains(k, "lost"), strings.Contains(k, "disconnect"), strings.Contains(k, "fail"):
		return "alert"
	case strings.Contains(k, "restart"), strings.Contains(k, "upgrade"), strings.Contains(k, "roam"):
		return "warn"
	case strings.Contains(k, "connected"), strings.Contains(k, "speedtest"):
		return "ok"
	}
	return "info"
}

func levelFromSeverity(sev, key string) string {
	switch strings.ToUpper(sev) {
	case "HIGH", "VERY_HIGH", "CRITICAL":
		return "alert"
	case "MEDIUM":
		return "warn"
	}
	return eventLevel(key)
}
