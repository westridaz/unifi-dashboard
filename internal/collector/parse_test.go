package collector

import (
	"testing"
	"time"
)

func TestNum(t *testing.T) {
	m := map[string]any{"a": "17.5", "b": 3.0, "c": true, "d": "x"}
	if num(m, "a") != 17.5 || num(m, "b") != 3 || num(m, "c") != 1 || num(m, "d") != 0 || num(m, "missing", "b") != 3 {
		t.Fatal("num parsed wrong")
	}
}

func TestLinkSpeed(t *testing.T) {
	for in, want := range map[int]string{100: "100 Mbps", 1000: "1 GbE", 2500: "2.5 GbE", 10000: "10 GbE"} {
		if got := linkSpeed(in); got != want {
			t.Errorf("linkSpeed(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestIsGatewayModel(t *testing.T) {
	for _, m := range []string{"UDM SE", "UDMPROSE", "UDM-Pro", "UCG-Ultra", "UXG-Lite", "UDR"} {
		if !isGatewayModel(m) {
			t.Errorf("%q should be a gateway", m)
		}
	}
	for _, m := range []string{"U6-Pro", "USW-Pro-24-PoE", "U7 Pro", "USW Flex Mini"} {
		if isGatewayModel(m) {
			t.Errorf("%q should not be a gateway", m)
		}
	}
}

func TestSystemLogMessage(t *testing.T) {
	d := map[string]any{
		"key":         "TRAFFIC_BLOCKED_KNOWN_SOURCE_CLIENT",
		"message_raw": "Blocked traffic from {CLIENT} to {DESTINATION}",
		"parameters":  map[string]any{"CLIENT": map[string]any{"id": "x", "name": "Ring-woonkamer"}, "DESTINATION": map[string]any{"ip": "1.2.3.4"}},
	}
	if got := systemLogMessage(d, "TRAFFIC_BLOCKED_KNOWN_SOURCE_CLIENT"); got != "Blocked traffic from Ring-woonkamer to 1.2.3.4" {
		t.Fatalf("got %q", got)
	}
	if got := systemLogMessage(map[string]any{}, "TRAFFIC_BLOCKED_KNOWN_SOURCE_CLIENT"); got != "Traffic blocked known source client" {
		t.Fatalf("got %q", got)
	}
}

func TestLinkName(t *testing.T) {
	if got := linkName("WAN_LTE_FAILOVER"); got != "LTE failover" {
		t.Fatalf("got %q", got)
	}
	if got := linkName("WAN2"); got != "WAN2" {
		t.Fatalf("got %q", got)
	}
}

func TestFailoverOnlyInUptimeStats(t *testing.T) {
	gw := map[string]any{"wan1": map[string]any{"up": true, "ip": "1.2.3.4", "is_uplink": true, "latency": 4.0}}
	stats := map[string]map[string]any{"WAN": {"availability": 100.0}, "WAN_LTE_FAILOVER": {"availability": 100.0, "latency_average": 40.0}}
	links, lte := wanLinks(gw, nil, stats, WAN{ISP: "KPN"})
	if lte != nil || len(links) != 2 {
		t.Fatalf("links %+v", links)
	}
	if !links[0].Active || links[0].ISP != "KPN" || links[1].Name != "LTE failover" || links[1].Kind != "lte" || links[1].Active || !links[1].Up {
		t.Fatalf("links %+v", links)
	}
}

func TestLTEModel(t *testing.T) {
	for _, m := range []string{"ULTEPEU", "ULTEPUS", "ULTE", "U5GMAX"} {
		if deviceType(m) != "lte" {
			t.Errorf("%s should be lte", m)
		}
	}
	if deviceType("U7LT") == "lte" || deviceType("uap") == "lte" {
		t.Error("U7LT/uap should not be lte")
	}
}

func TestBandName(t *testing.T) {
	for in, want := range map[string]string{"eutran-3": "B3", "EUTRAN-20": "B20", "nr5g-78": "n78", "B7": "B7", "weird": "weird"} {
		if got := bandName(in); got != want {
			t.Errorf("bandName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestThreatLabel(t *testing.T) {
	d := map[string]any{"title_raw": "Threat Detected", "subcategory": "SECURITY_INTRUSION_PREVENTION"}
	if got := threatLabel(d); got != "Threat detected · Intrusion prevention" {
		t.Fatalf("got %q", got)
	}
}

func TestCounterRate(t *testing.T) {
	c := &Collector{}
	t0 := time.Unix(1000, 0)
	if rx, tx := c.counterRate("sw#1", t0, 1000, 500); rx != 0 || tx != 0 {
		t.Fatal("first look must give 0")
	}
	if rx, tx := c.counterRate("sw#1", t0.Add(10*time.Second), 11000, 1750); rx != 8000 || tx != 1000 {
		t.Fatalf("rate %v %v", rx, tx)
	}
	if rx, _ := c.counterRate("sw#1", t0.Add(20*time.Second), 10, 10); rx != 0 {
		t.Fatal("a counter reset must not give a negative or huge rate")
	}
}

func TestPolicyName(t *testing.T) {
	cases := []logEntry{
		{Params: map[string]any{"POLICY": map[string]any{"name": "Block IoT"}}},
		{Params: map[string]any{"FIREWALL_POLICY_NAME": map[string]any{"name": "Block IoT"}}},
		{Params: map[string]any{"TRAFFIC_RULE": "Block IoT"}},
		{Msg: "HWE-p1-meter was blocked from accessing ROUTER by the Block IoT Firewall Policy."},
	}
	for i, e := range cases {
		if got := policyName(e); got != "Block IoT" {
			t.Errorf("case %d: %q", i, got)
		}
	}
}

func TestClientTraffic(t *testing.T) {
	port := &Port{RxBps: 80, TxBps: 160}
	for _, x := range []struct {
		name          string
		c             map[string]any
		wired         bool
		port          *Port
		rx, tx, total float64
	}{
		{"wifi", map[string]any{"tx_bytes-r": 10.0, "rx_bytes-r": 1.0, "tx_bytes": 5.0, "rx_bytes": 6.0}, false, nil, 80, 8, 11},
		{"wired fields", map[string]any{"wired-tx_bytes-r": 10.0, "wired-rx_bytes-r": 1.0, "wired-tx_bytes": 5.0, "wired-rx_bytes": 6.0, "tx_bytes-r": 99.0}, true, port, 80, 8, 11},
		{"wired, older fields", map[string]any{"tx_bytes-r": 10.0, "rx_bytes-r": 1.0}, true, nil, 80, 8, 0},
		{"wired, only the port", map[string]any{}, true, port, 160, 80, 0},
		{"wired, shared port", map[string]any{}, true, nil, 0, 0, 0},
	} {
		if rx, tx, total := clientTraffic(x.c, x.wired, x.port); rx != x.rx || tx != x.tx || total != x.total {
			t.Errorf("%s: got %v %v %v", x.name, rx, tx, total)
		}
	}
}
