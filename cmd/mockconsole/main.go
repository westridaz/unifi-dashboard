// mockconsole is a fake UniFi OS console for developing the dashboard
// without a real UDM. It answers the endpoints the collector uses with
// made-up data. Run:  go run ./cmd/mockconsole   (listens on :9443, plain HTTP)
//
// Then: UNIFI_HOST=http://127.0.0.1:9443 UNIFI_USER=demo UNIFI_PASS=demo DATA_DIR=./data go run ./cmd/unifi-dashboard
package main

import (
	"encoding/json"
	"log"
	"math"
	"math/rand"
	"net/http"
	"os"
	"strconv"
	"time"
)

type M = map[string]any

func main() {
	addr := ":9443"
	if v := os.Getenv("MOCK_LISTEN"); v != "" {
		addr = v
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "TOKEN", Value: "mock", Path: "/"})
		w.Header().Set("X-Csrf-Token", "mock-csrf")
		w.Write([]byte(`{"username":"demo"}`))
	})
	// AdGuard Home's /control/stats (user demo/demo), for ADGUARD_URL=http://127.0.0.1:9443
	mux.HandleFunc("GET /control/stats", func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "demo" || p != "demo" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		q, b := make([]int, 24), make([]int, 24)
		for i := range q {
			q[i] = 1800 + (i*397)%900
			b[i] = q[i] / 7
		}
		json.NewEncoder(w).Encode(map[string]any{
			"num_dns_queries": 61234, "num_blocked_filtering": 8120, "num_replaced_safebrowsing": 3, "num_replaced_parental": 0,
			"avg_processing_time": 0.0123, "time_units": "hours", "dns_queries": q, "blocked_filtering": b,
			"top_queried_domains": []map[string]int{{"time.apple.com": 4120}, {"graph.facebook.com": 2890}, {"www.google.com": 2210}},
			"top_blocked_domains": []map[string]int{{"app-measurement.com": 1810}, {"ads.example.net": 940}, {"telemetry.example.com": 512}},
			"top_clients":         []map[string]int{{"10.0.30.21": 14100}, {"10.0.10.30": 9020}, {"10.0.1.44": 5100}, {"10.0.99.7": 800}},
		})
	})
	legacy := func(path string, f func(r *http.Request) any) {
		mux.HandleFunc("/proxy/network/api/s/default/"+path, func(w http.ResponseWriter, r *http.Request) {
			if c, err := r.Cookie("TOKEN"); err != nil || c.Value != "mock" {
				http.Error(w, `{"meta":{"rc":"error","msg":"api.err.LoginRequired"}}`, http.StatusUnauthorized)
				return
			}
			json.NewEncoder(w).Encode(M{"meta": M{"rc": "ok"}, "data": f(r)})
		})
	}
	legacy("stat/health", func(*http.Request) any { return health() })
	legacy("stat/device", func(*http.Request) any { return devices() })
	legacy("stat/sta", func(*http.Request) any { return clients() })
	legacy("rest/networkconf", func(*http.Request) any { return networks() })
	legacy("rest/user", func(*http.Request) any { return make([]M, 112) })
	legacy("stat/sitedpi", func(*http.Request) any { return dpi() })
	legacy("stat/report/archive.speedtest", func(*http.Request) any { return speedtests() })
	legacy("stat/report/5minutes.gw", func(*http.Request) any { return fiveMin() })
	legacy("stat/ips/event", func(*http.Request) any { return ips() })
	legacy("stat/event", func(*http.Request) any { return events() })
	legacy("get/setting/ips", func(*http.Request) any { return []M{{"ips_mode": "ips"}} })

	// Network 9+ system log, paged like the real one.
	mux.HandleFunc("POST /proxy/network/v2/api/site/default/system-log/all", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			From int64 `json:"timestampFrom"`
			To   int64 `json:"timestampTo"`
			Size int   `json:"pageSize"`
			Page int   `json:"pageNumber"`
		}
		json.NewDecoder(r.Body).Decode(&q)
		var rows []M
		for _, e := range systemLog() {
			if t := e["timestamp"].(int64); t >= q.From && t <= q.To {
				rows = append(rows, e)
			}
		}
		if q.Size <= 0 {
			q.Size = 50
		}
		lo, hi := q.Page*q.Size, (q.Page+1)*q.Size
		if lo > len(rows) {
			lo = len(rows)
		}
		if hi > len(rows) {
			hi = len(rows)
		}
		json.NewEncoder(w).Encode(M{"data": rows[lo:hi], "totalCount": len(rows)})
	})

	// Integration API
	integ := func(path string, v any) {
		mux.HandleFunc("GET /proxy/network/integration/v1/"+path, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-API-Key") != "demo" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			json.NewEncoder(w).Encode(v)
		})
	}
	integ("sites", M{"offset": 0, "limit": 200, "count": 1, "totalCount": 1, "data": []M{{"id": "s1", "internalReference": "default", "name": "Default"}}})
	idevs := []M{}
	for _, d := range devices() {
		feat := map[string][]string{"udm": {"gateway", "switching"}, "usw": {"switching"}, "uap": {"accessPoint"}}[d["type"].(string)]
		idevs = append(idevs, M{"id": d["_id"], "name": d["name"], "model": d["model"], "macAddress": d["mac"], "ipAddress": d["ip"], "state": "ONLINE", "features": feat})
		id := d["_id"].(string)
		integ("sites/s1/devices/"+id, M{"id": id, "firmwareVersion": d["version"], "firmwareUpdatable": d["upgradable"]})
		integ("sites/s1/devices/"+id+"/statistics/latest", M{"uptimeSec": d["uptime"], "cpuUtilizationPct": 14.5, "memoryUtilizationPct": 48.0, "uplink": M{"rxRateBps": 380e6, "txRateBps": 31e6}})
	}
	integ("sites/s1/devices", M{"offset": 0, "limit": 200, "count": len(idevs), "totalCount": len(idevs), "data": idevs})
	icl := []M{}
	for _, c := range clients() {
		t := "WIRELESS"
		if c["is_wired"] == true {
			t = "WIRED"
		}
		icl = append(icl, M{"type": t, "name": c["name"], "ipAddress": c["ip"], "macAddress": c["mac"], "connectedAt": time.Now().Add(-time.Duration(c["uptime"].(int)) * time.Second).Format(time.RFC3339)})
	}
	integ("sites/s1/clients", M{"offset": 0, "limit": 200, "count": len(icl), "totalCount": len(icl), "data": icl})

	log.Printf("mock console on %s (user demo/demo, API key demo)", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}

func wave(base, amp float64) float64 {
	t := float64(time.Now().Unix())
	return math.Max(0, base+amp*math.Sin(t/40)+rand.Float64()*amp*0.4)
}

func health() []M {
	return []M{
		{"subsystem": "wan", "status": "ok", "wan_ip": "203.0.113.7", "isp_name": "Example ISP", "rx_bytes-r": wave(45e6, 25e6), "tx_bytes-r": wave(4e6, 2e6),
			"gw_system-stats": M{"cpu": "17.8", "mem": "61.2", "uptime": "1051200"}, "gw_name": "Dream Machine SE", "gw_version": "4.3.6",
			"uptime_stats": M{"WAN": M{"availability": 100.0, "latency_average": 9}, "WAN_LTE_FAILOVER": M{"availability": 100.0, "latency_average": 41}}},
		{"subsystem": "www", "status": "ok", "latency": 9, "drops": 0},
		{"subsystem": "wlan", "num_user": 31}, {"subsystem": "lan", "num_user": 16},
	}
}

func apRadios(chNg, chNa int, cuNg, cuNa float64, staNg, staNa int, upPort int) M {
	return M{
		"radio_table":       []M{{"radio": "ng", "ht": "20"}, {"radio": "na", "ht": "80"}},
		"radio_table_stats": []M{{"radio": "ng", "channel": chNg, "cu_total": cuNg, "tx_power": 17, "num_sta": staNg, "satisfaction": 92}, {"radio": "na", "channel": chNa, "cu_total": cuNa, "tx_power": 22, "num_sta": staNa, "satisfaction": 97}},
		"vap_table":         []M{{"essid": "Home", "radio": "na", "num_sta": staNa - 1}, {"essid": "Home", "radio": "ng", "num_sta": 1}, {"essid": "IoT", "radio": "ng", "num_sta": staNg - 1}, {"essid": "Guest", "radio": "na", "num_sta": 1}},
		"uplink":            M{"uplink_mac": "aa:00:00:00:00:02", "uplink_remote_port": upPort},
	}
}

func merge(a, b M) M {
	for k, v := range b {
		a[k] = v
	}
	return a
}

func devices() []M {
	ports := []M{}
	for i := 1; i <= 24; i++ {
		up := i%5 != 0 && i < 22
		p := M{"port_idx": i, "name": "Port " + itoa(i), "up": up, "speed": 1000, "full_duplex": true, "rx_bytes-r": float64(i*37000) * rand.Float64(), "tx_bytes-r": float64(i*91000) * rand.Float64()}
		if i == 5 {
			p["rx_errors"] = 14
		}
		if i == 24 {
			p["up"], p["speed"], p["is_uplink"], p["media"] = true, 10000, true, "SFP+"
		}
		if i == 3 {
			p["speed"] = 2500
		}
		if i == 9 {
			p["speed"] = 10000
		}
		if i == 14 {
			p["speed"] = 100
		}
		if i >= 6 && i <= 8 {
			p["poe_enable"] = true
			p["poe_power"] = "6.4"
		}
		if !up && i != 24 {
			p["speed"] = 0
		}
		ports = append(ports, p)
	}
	return []M{
		{"_id": "d1", "name": "Dream Machine SE", "model": "UDMPROSE", "type": "udm", "mac": "aa:00:00:00:00:01", "ip": "10.0.1.1", "version": "4.3.6", "state": 1, "uptime": 1051200,
			"system-stats": M{"cpu": "17.8", "mem": "61.2"}, "temperatures": []M{{"name": "CPU", "value": 52.0}},
			"wan1":   M{"ipv6": []any{"2001:db8::1"}, "up": true, "ip": "203.0.113.7", "ifname": "eth8", "name": "wan", "isp_name": "Example ISP"},
			"wan2":   M{"up": true, "ip": "10.64.12.9", "ifname": "eth9", "name": "wan2", "type": "lte"},
			"uplink": M{"ifname": "eth8", "name": "wan"}},
		{"_id": "d6", "name": "LTE Backup", "model": "ULTEPEU", "type": "ulte", "mac": "aa:00:00:00:00:06", "ip": "10.0.1.20", "version": "1.1.4", "state": 1, "uptime": 1555200,
			"system-stats": M{"cpu": "4", "mem": "30"}, "lte_connected": true, "lte_failover": false, "lte_networkoperator": "Example Mobile", "lte_mode": "lte",
			"lte_band": "B20", "lte_signal": 4, "lte_rssi": -67, "lte_rsrp": -93, "lte_rsrq": -11, "lte_sinr": 14, "lte_ip": "10.64.12.9"},
		{"_id": "d2", "name": "Core switch", "model": "USW-Pro-24-PoE", "type": "usw", "mac": "aa:00:00:00:00:02", "ip": "10.0.1.2", "version": "7.1.26", "state": 1, "uptime": 3542400,
			"system-stats": M{"cpu": "9", "mem": "38"}, "num_sta": 16, "port_table": ports, "total_max_power": 400},
		merge(M{"_id": "d3", "name": "U6 Pro Living", "model": "U6-Pro", "type": "uap", "mac": "aa:00:00:00:00:03", "ip": "10.0.1.11", "version": "6.7.31", "state": 1, "uptime": 21600,
			"system-stats": M{"cpu": "22", "mem": "47"}, "num_sta": 14, "upgradable": true, "upgrade_to_firmware": "6.7.35"}, apRadios(1, 36, 58, 21, 5, 9, 6)),
		merge(M{"_id": "d4", "name": "U6 Pro Office", "model": "U6-Pro", "type": "uap", "mac": "aa:00:00:00:00:04", "ip": "10.0.1.12", "version": "6.7.31", "state": 1, "uptime": 1555200,
			"system-stats": M{"cpu": "14", "mem": "44"}, "num_sta": 9}, apRadios(6, 100, 34, 9, 3, 6, 7)),
		merge(M{"_id": "d5", "name": "U6 Lite Hallway", "model": "U6-Lite", "type": "uap", "mac": "aa:00:00:00:00:05", "ip": "10.0.1.13", "version": "6.7.31", "state": 1, "uptime": 1555200,
			"system-stats": M{"cpu": "11", "mem": "52"}, "num_sta": 8}, apRadios(11, 149, 47, 15, 4, 4, 8)),
	}
}

func networks() []M {
	return []M{
		{"_id": "n1", "name": "LAN", "purpose": "corporate", "ip_subnet": "10.0.1.1/24"},
		{"_id": "n60", "name": "Cameras", "purpose": "corporate", "vlan_enabled": true, "vlan": 60, "ip_subnet": "10.0.60.1/24"},
		{"_id": "n10", "name": "Servers", "purpose": "corporate", "vlan_enabled": true, "vlan": 10, "ip_subnet": "10.0.10.1/24"},
		{"_id": "n30", "name": "IoT", "purpose": "corporate", "vlan_enabled": true, "vlan": 30},
		{"_id": "n40", "name": "Storage", "purpose": "corporate", "vlan_enabled": true, "vlan": 40},
		{"_id": "n50", "name": "Guest", "purpose": "guest", "vlan_enabled": true, "vlan": 50},
		{"_id": "w1", "name": "Internet 1", "purpose": "wan"},
	}
}

func clients() []M {
	w := func(name, mac, ip, net, ap, radio string, sig, up int, rx, tx, tot float64) M {
		return M{"name": name, "mac": mac, "ip": ip, "network_id": net, "is_wired": false, "ap_mac": ap, "radio": radio, "radio_proto": "ax", "signal": sig, "uptime": up, "tx_bytes-r": wave(rx, rx/3), "rx_bytes-r": tx, "tx_bytes": tot, "rx_bytes": tot / 10}
	}
	l := func(name, mac, ip, net, sw string, port, rate, up int, rx, tx, tot float64) M {
		return M{"name": name, "mac": mac, "ip": ip, "network_id": net, "is_wired": true, "sw_mac": sw, "sw_port": port, "wired_rate_mbps": rate, "uptime": up, "tx_bytes-r": wave(rx, rx/3), "rx_bytes-r": tx, "tx_bytes": tot, "rx_bytes": tot / 8}
	}
	return []M{
		l("kms", "a8:a1:59:00:00:3e", "10.0.10.30", "n10", "aa:00:00:00:00:02", 3, 2500, 3542400, 10.5e6, 1.5e6, 21.7e9),
		w("Living room TV", "3c:01:ef:00:00:a2", "10.0.30.21", "n30", "aa:00:00:00:00:03", "na", -52, 21600, 26e6, 0.25e6, 38.2e9),
		w("MacBook Pro", "f4:d4:88:00:00:19", "10.0.1.44", "n1", "aa:00:00:00:00:04", "na", -48, 10800, 3.9e6, 0.5e6, 9.4e9),
		l("nas-1", "00:11:32:00:00:7c", "10.0.40.10", "n40", "aa:00:00:00:00:02", 9, 10000, 1555200, 0.25e6, 0.12e6, 6.1e9),
		w("iPhone", "da:3f:11:00:00:02", "10.0.1.52", "n1", "aa:00:00:00:00:05", "na", -71, 3120, 0.12e6, 0.02e6, 2.3e9),
		w("Thermostat", "d8:f1:5b:00:00:0a", "10.0.30.33", "n30", "aa:00:00:00:00:05", "ng", -79, 777600, 200, 100, 0.02e9),
		w("Guest phone", "6a:22:91:00:00:04", "10.0.50.104", "n50", "aa:00:00:00:00:03", "na", -58, 3600, 0.75e6, 0.1e6, 0.6e9),
		l("TEST-DNS", "bc:24:11:00:00:5d", "10.0.10.53", "n10", "aa:00:00:00:00:02", 4, 1000, 604800, 2000, 1000, 0.3e9),
	}
}

func dpi() []M {
	return []M{{"by_cat": []M{
		{"cat": 4, "rx_bytes": 39e9, "tx_bytes": 2.2e9}, {"cat": 14, "rx_bytes": 18e9, "tx_bytes": 0.6e9},
		{"cat": 3, "rx_bytes": 4.9e9, "tx_bytes": 8e9}, {"cat": 13, "rx_bytes": 7.4e9, "tx_bytes": 1e9},
		{"cat": 6, "rx_bytes": 2.1e9, "tx_bytes": 2e9}, {"cat": 18, "rx_bytes": 0.4e9, "tx_bytes": 0.2e9},
	}}}
}

func speedtests() []M {
	out := []M{}
	now := time.Now()
	for i := 6; i >= 0; i-- {
		d := 940.0 - rand.Float64()*40
		if i == 2 {
			d = 611
		}
		t := time.Date(now.Year(), now.Month(), now.Day()-i, 6, 0, 0, 0, time.Local)
		out = append(out, M{"time": t.UnixMilli(), "xput_download": d, "xput_upload": d / 9.6, "latency": 8 + rand.Intn(4)})
	}
	return out
}

func fiveMin() []M {
	out := []M{}
	now := time.Now().Truncate(5 * time.Minute)
	for i := 288; i > 0; i-- {
		t := now.Add(-time.Duration(i) * 5 * time.Minute)
		h := float64(t.Hour()) + float64(t.Minute())/60
		load := 0.15 + 0.85*math.Max(0, math.Sin((h-6)/24*2*math.Pi))
		rx := (60e6 + 340e6*load*(0.7+rand.Float64()*0.6)) / 8 * 300
		out = append(out, M{"time": t.UnixMilli(), "wan-rx_bytes": rx, "wan-tx_bytes": rx / 11})
	}
	return out
}

func ips() []M {
	now := time.Now().UnixMilli()
	rows := []M{}
	sigs := []struct {
		s, src, cc, dst, act string
		sev                  int
	}{
		{"ET SCAN Suspicious inbound to SSH", "185.220.101.4", "DE", "203.0.113.7", "blocked", 1},
		{"ET POLICY Outbound DNS to non-local resolver", "10.0.30.33", "", "8.8.8.8", "blocked", 2},
		{"GPL ICMP_INFO PING", "198.51.100.23", "US", "203.0.113.7", "allowed", 3},
		{"ET DROP Spamhaus DROP listed traffic inbound", "45.95.147.2", "NL", "203.0.113.7", "blocked", 1},
	}
	for i := 0; i < 1284; i++ {
		s := sigs[i%len(sigs)]
		rows = append(rows, M{"timestamp": now - int64(i)*470000, "inner_alert_signature": s.s, "inner_alert_severity": s.sev, "src_ip": s.src, "src_ip_country": s.cc, "dest_ip": s.dst, "inner_alert_action": s.act})
	}
	return rows
}

func events() []M {
	now := time.Now().UnixMilli()
	return []M{
		{"key": "EVT_IPS_IpsAlert", "msg": "IPS blocked ET SCAN from 185.220.101.4", "time": now - 120000},
		{"key": "EVT_AP_Restarted", "msg": "U6 Pro Living restarted", "time": now - 6600000},
		{"key": "EVT_WU_Connected", "msg": "Thermostat connected to IoT", "time": now - 12000000},
		{"key": "EVT_GW_WANTransition", "msg": "Speed test finished: 941 / 98 Mbps", "time": now - 33000000},
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

var logStart = time.Now()

// systemLog is a day of made-up system-log lines, newest first. Their times
// stay fixed while the mock runs, so paging behaves like the real console.
func systemLog() []M {
	now := logStart.UnixMilli()
	type cl struct{ name, mac string }
	iot := []cl{{"Thermostat", "d8:f1:5b:00:00:0a"}, {"Living room TV", "3c:01:ef:00:00:a2"}, {"Guest phone", "6a:22:91:00:00:04"}}
	var out []M
	for i := 0; i < 260; i++ {
		t := now - int64(i)*330000 - int64(i%7)*41000
		c := iot[i%3]
		switch {
		case i%9 == 4:
			out = append(out, M{"id": "r" + itoa(i), "key": "CLIENT_ROAMED_2", "category": "CLIENT_DEVICES", "severity": "LOW", "timestamp": t,
				"message_raw": "{CLIENT} roamed from {FROM} to {TO}.", "parameters": M{"CLIENT": M{"id": "f4:d4:88:00:00:19", "name": "MacBook Pro"}, "FROM": M{"name": "U6 Pro Office"}, "TO": M{"name": "U6 Lite Hallway"}}})
		case i%11 == 2:
			out = append(out, M{"id": "c" + itoa(i), "key": "CLIENT_CONNECTED_WIRELESS_2", "category": "CLIENT_DEVICES", "severity": "LOW", "timestamp": t,
				"message_raw": "{CLIENT} connected to {SSID} on {DEVICE}.", "parameters": M{"CLIENT": M{"id": "f4:d4:88:00:00:19", "name": "MacBook Pro"}, "SSID": M{"name": "Home"}, "DEVICE": M{"name": "U6 Pro Office"}}})
		default:
			pol, dst := "Block Untrusted to GW", M{"id": "d1", "name": "Dream Machine SE"}
			if i%4 == 0 {
				pol, dst = "Block IoT to LAN", M{"id": "f4:d4:88:00:00:19", "name": "MacBook Pro"}
			}
			out = append(out, M{"id": "b" + itoa(i), "key": "TRAFFIC_BLOCKED_KNOWN_SOURCE_CLIENT_AND_DESTINATION_DEVICE", "category": "SECURITY", "severity": "LOW", "timestamp": t,
				"message_raw": "{CLIENT} was blocked from accessing {DEVICE} by the {POLICY} Firewall Policy.",
				"parameters":  M{"CLIENT": M{"id": c.mac, "name": c.name}, "DEVICE": dst, "POLICY": M{"id": "p", "name": pol}}})
		}
	}
	return out
}
