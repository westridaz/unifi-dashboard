package server

import (
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/westridaz/unifi-dashboard/internal/collector"
)

// metrics writes the snapshot in the Prometheus text format. Per-client
// series are only included with METRICS_CLIENTS=true, as they can be many.
func metrics(col *collector.Collector, withClients bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := col.Snapshot()
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		m := &promWriter{w: w}

		m.help("unifi_dashboard_info", "gauge", "Dashboard build and console site.")
		m.val("unifi_dashboard_info", 1, "version", s.Version.Current, "site", s.Site, "mode", s.Mode)
		m.help("unifi_source_ok", "gauge", "1 when the dashboard could read this part of the console.")
		for _, k := range sortedKeys(s.Sources) {
			m.val("unifi_source_ok", b2f(s.Sources[k] == "ok"), "source", k)
		}
		if s.UpdatedAt.IsZero() {
			return
		}
		m.help("unifi_last_poll_timestamp_seconds", "gauge", "When the console was last read.")
		m.val("unifi_last_poll_timestamp_seconds", float64(s.UpdatedAt.Unix()))

		// Internet
		m.help("unifi_wan_up", "gauge", "1 when the WAN reports internet.")
		m.val("unifi_wan_up", b2f(s.WAN.Status == "ok"))
		m.help("unifi_wan_receive_bits_per_second", "gauge", "WAN download right now.")
		m.val("unifi_wan_receive_bits_per_second", s.WAN.RxBps)
		m.help("unifi_wan_transmit_bits_per_second", "gauge", "WAN upload right now.")
		m.val("unifi_wan_transmit_bits_per_second", s.WAN.TxBps)
		if s.WAN.Latency >= 0 {
			m.help("unifi_wan_latency_milliseconds", "gauge", "Latency to the internet.")
			m.val("unifi_wan_latency_milliseconds", s.WAN.Latency)
		}
		m.help("unifi_wan_link_up", "gauge", "1 when this internet connection is up.")
		m.help("unifi_wan_link_active", "gauge", "1 when this internet connection carries the traffic.")
		m.help("unifi_wan_link_latency_milliseconds", "gauge", "Latency of this internet connection.")
		for _, l := range s.WAN.Links {
			lbl := []string{"link", l.Name, "kind", l.Kind, "isp", l.ISP}
			m.val("unifi_wan_link_up", b2f(l.Up), lbl...)
			m.val("unifi_wan_link_active", b2f(l.Active), lbl...)
			if l.Latency >= 0 {
				m.val("unifi_wan_link_latency_milliseconds", l.Latency, lbl...)
			}
		}
		if l := s.WAN.LTE; l != nil {
			lbl := []string{"device", l.Name, "operator", l.Operator, "band", l.Band}
			m.help("unifi_lte_connected", "gauge", "1 when the LTE backup reaches the internet.")
			m.val("unifi_lte_connected", b2f(l.Connected), lbl...)
			m.help("unifi_lte_failover_active", "gauge", "1 while traffic runs over LTE.")
			m.val("unifi_lte_failover_active", b2f(l.Active), lbl...)
			for _, k := range []struct{ key, name, unit string }{{"rsrp", "rsrp", "dbm"}, {"rsrq", "rsrq", "db"}, {"rssi", "rssi", "dbm"}, {"sinr", "sinr", "db"}} {
				if !l.Has[k.key] {
					continue
				}
				v := map[string]float64{"rsrp": l.RSRP, "rsrq": l.RSRQ, "rssi": l.RSSI, "sinr": l.SINR}[k.key]
				name := "unifi_lte_" + k.name + "_" + k.unit
				m.help(name, "gauge", "LTE "+strings.ToUpper(k.name)+".")
				m.val(name, v, lbl...)
			}
		}

		// Gateway
		m.help("unifi_gateway_cpu_percent", "gauge", "Gateway CPU use.")
		m.val("unifi_gateway_cpu_percent", s.Gateway.CPU)
		m.help("unifi_gateway_memory_percent", "gauge", "Gateway memory use.")
		m.val("unifi_gateway_memory_percent", s.Gateway.Mem)
		if s.Gateway.Temp >= 0 {
			m.help("unifi_gateway_temperature_celsius", "gauge", "Gateway temperature.")
			m.val("unifi_gateway_temperature_celsius", s.Gateway.Temp)
		}

		// Clients
		m.help("unifi_clients", "gauge", "Connected clients by connection type.")
		m.val("unifi_clients", float64(s.Counts.Wifi), "type", "wifi")
		m.val("unifi_clients", float64(s.Counts.Wired), "type", "wired")
		m.help("unifi_network_clients", "gauge", "Connected clients per network.")
		m.help("unifi_network_receive_bits_per_second", "gauge", "Download of a network's clients right now.")
		m.help("unifi_network_transmit_bits_per_second", "gauge", "Upload of a network's clients right now.")
		for _, n := range s.Networks {
			lbl := []string{"network", n.Name, "vlan", strconv.Itoa(n.VLAN)}
			m.val("unifi_network_clients", float64(n.Clients), lbl...)
			m.val("unifi_network_receive_bits_per_second", n.RxBps, lbl...)
			m.val("unifi_network_transmit_bits_per_second", n.TxBps, lbl...)
		}
		if withClients {
			m.help("unifi_client_receive_bits_per_second", "gauge", "A client's download right now.")
			m.help("unifi_client_transmit_bits_per_second", "gauge", "A client's upload right now.")
			m.help("unifi_client_signal_dbm", "gauge", "A Wi-Fi client's signal.")
			for _, c := range s.Clients {
				lbl := []string{"client", c.Name, "mac", c.MAC, "network", c.Network}
				m.val("unifi_client_receive_bits_per_second", c.RxBps, lbl...)
				m.val("unifi_client_transmit_bits_per_second", c.TxBps, lbl...)
				if c.Signal != 0 {
					m.val("unifi_client_signal_dbm", float64(c.Signal), lbl...)
				}
			}
		}

		// Devices, ports and radios
		m.help("unifi_device_up", "gauge", "1 when the device is online.")
		m.help("unifi_device_cpu_percent", "gauge", "Device CPU use.")
		m.help("unifi_device_memory_percent", "gauge", "Device memory use.")
		m.help("unifi_device_uptime_seconds", "gauge", "Device uptime.")
		m.help("unifi_device_clients", "gauge", "Clients on the device.")
		m.help("unifi_device_update_available", "gauge", "1 when a firmware update is available.")
		m.help("unifi_port_up", "gauge", "1 when the switch port has link.")
		m.help("unifi_port_speed_megabits", "gauge", "Negotiated link speed.")
		m.help("unifi_port_receive_bits_per_second", "gauge", "Traffic into the switch on this port.")
		m.help("unifi_port_transmit_bits_per_second", "gauge", "Traffic out of the switch on this port.")
		m.help("unifi_port_poe_watts", "gauge", "PoE power delivered on this port.")
		m.help("unifi_port_errors", "gauge", "Receive and transmit errors on this port since the switch started.")
		m.help("unifi_radio_utilisation_percent", "gauge", "Channel utilisation of an access point's radio.")
		m.help("unifi_radio_clients", "gauge", "Clients on an access point's radio.")
		for _, d := range s.Devices {
			lbl := []string{"device", d.Name, "model", d.Model, "type", d.Type}
			m.val("unifi_device_up", b2f(d.Online), lbl...)
			m.val("unifi_device_cpu_percent", d.CPU, lbl...)
			m.val("unifi_device_memory_percent", d.Mem, lbl...)
			m.val("unifi_device_uptime_seconds", float64(d.Uptime), lbl...)
			if d.Type != "gateway" {
				m.val("unifi_device_clients", float64(d.Clients), lbl...)
			}
			m.val("unifi_device_update_available", b2f(d.Upgrade != ""), lbl...)
			if d.Type != "ap" {
				for _, p := range d.Ports {
					pl := []string{"device", d.Name, "port", strconv.Itoa(p.Idx), "name", p.Name}
					m.val("unifi_port_up", b2f(p.Up), pl...)
					if p.Up {
						m.val("unifi_port_speed_megabits", float64(p.Speed), pl...)
						m.val("unifi_port_receive_bits_per_second", p.RxBps, pl...)
						m.val("unifi_port_transmit_bits_per_second", p.TxBps, pl...)
					}
					if p.PoE > 0 {
						m.val("unifi_port_poe_watts", p.PoE, pl...)
					}
					m.val("unifi_port_errors", p.Errors, pl...)
				}
			}
			for _, rd := range d.Radios {
				rl := []string{"device", d.Name, "band", rd.Band, "channel", strconv.Itoa(rd.Channel)}
				m.val("unifi_radio_utilisation_percent", rd.Utilisation, rl...)
				m.val("unifi_radio_clients", float64(rd.Clients), rl...)
			}
		}

		// Security and speed
		if s.Sources["alerts"] == "ok" {
			m.help("unifi_threats_7d", "gauge", "IDS/IPS detections in the last 7 days.")
			m.val("unifi_threats_7d", float64(s.Threats.Count7d))
		}
		if d := s.DNS; d != nil {
			m.help("unifi_dns_queries", "gauge", "DNS queries in AdGuard's statistics period.")
			m.val("unifi_dns_queries", d.Queries)
			m.help("unifi_dns_blocked", "gauge", "DNS queries AdGuard blocked in its statistics period.")
			m.val("unifi_dns_blocked", d.Blocked)
			m.help("unifi_dns_processing_seconds", "gauge", "Average DNS processing time.")
			m.val("unifi_dns_processing_seconds", d.AvgMs/1000)
			m.help("unifi_dns_client_queries", "gauge", "DNS queries per top client in AdGuard's statistics period.")
			for _, c := range d.Clients {
				m.val("unifi_dns_client_queries", c.Queries, "ip", c.IP, "name", c.Name)
			}
		}
		if b := s.Blocks; b != nil {
			m.help("unifi_firewall_blocks_24h", "gauge", "Firewall blocks in the last 24 hours.")
			m.val("unifi_firewall_blocks_24h", float64(b.Total))
		}
		if n := len(s.SpeedTests); n > 0 {
			t := s.SpeedTests[n-1]
			m.help("unifi_speedtest_download_megabits", "gauge", "Last speed test, download.")
			m.val("unifi_speedtest_download_megabits", t.Down)
			m.help("unifi_speedtest_upload_megabits", "gauge", "Last speed test, upload.")
			m.val("unifi_speedtest_upload_megabits", t.Up)
			m.help("unifi_speedtest_timestamp_seconds", "gauge", "When the last speed test ran.")
			m.val("unifi_speedtest_timestamp_seconds", float64(t.Time/1000))
		}
	}
}

type promWriter struct{ w io.Writer }

func (p *promWriter) help(name, typ, text string) {
	fmt.Fprintf(p.w, "# HELP %s %s\n# TYPE %s %s\n", name, text, name, typ)
}

func (p *promWriter) val(name string, v float64, labels ...string) {
	var b strings.Builder
	b.WriteString(name)
	if len(labels) > 0 {
		b.WriteByte('{')
		for i := 0; i+1 < len(labels); i += 2 {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(labels[i])
			b.WriteString(`="`)
			b.WriteString(escLabel(labels[i+1]))
			b.WriteByte('"')
		}
		b.WriteByte('}')
	}
	fmt.Fprintf(p.w, "%s %s\n", b.String(), strconv.FormatFloat(v, 'g', -1, 64))
}

func escLabel(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`).Replace(s)
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
