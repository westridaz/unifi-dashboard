package collector

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// DNS is what AdGuard Home (or aa, for the whole fleet) reports.
type DNS struct {
	Source     string     `json:"source"` // the URL's host
	Queries    float64    `json:"queries"`
	Blocked    float64    `json:"blocked"`
	BlockedPct float64    `json:"blockedPct"`
	AvgMs      float64    `json:"avgMs"`
	Units      string     `json:"units"`   // hours | days
	Series     []DNSPoint `json:"series"`  // oldest first
	Domains    []Count    `json:"domains"` // most queried
	BlockedTop []Count    `json:"blockedDomains"`
	Clients    []DNSPeer  `json:"clients"`
}

type DNSPoint struct {
	Queries float64 `json:"q"`
	Blocked float64 `json:"b"`
}

// DNSPeer is a top client, matched to a UniFi client by IP where possible.
type DNSPeer struct {
	IP      string  `json:"ip"`
	Name    string  `json:"name"`
	MAC     string  `json:"mac,omitempty"`
	Queries float64 `json:"queries"`
}

var adguardHC = map[bool]*http.Client{}

func (col *Collector) pollAdGuard(ctx context.Context) (*DNS, error) {
	cfg := col.cfg
	hc := adguardHC[cfg.AdGuardVerifyTLS]
	if hc == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: !cfg.AdGuardVerifyTLS} //nolint:gosec // opt-out for self-signed AdGuard
		hc = &http.Client{Timeout: 20 * time.Second, Transport: tr}
		adguardHC[cfg.AdGuardVerifyTLS] = hc
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, cfg.AdGuardURL+"/control/stats", nil)
	if cfg.AdGuardUser != "" {
		req.SetBasicAuth(cfg.AdGuardUser, cfg.AdGuardPass)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("AdGuard refused the login (HTTP %d): check ADGUARD_USER and ADGUARD_PASS", resp.StatusCode)
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, fmt.Errorf("AdGuard rate-limited the login (HTTP 429)")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("AdGuard /control/stats: HTTP %d", resp.StatusCode)
	}
	var raw map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("AdGuard /control/stats: %w", err)
	}
	return parseAdGuardStats(raw, cfg.AdGuardURL), nil
}

func parseAdGuardStats(raw map[string]any, url string) *DNS {
	d := &DNS{
		Source:  strings.TrimPrefix(strings.TrimPrefix(url, "https://"), "http://"),
		Queries: num(raw, "num_dns_queries"),
		Blocked: num(raw, "num_blocked_filtering") + num(raw, "num_replaced_safebrowsing") + num(raw, "num_replaced_parental"),
		AvgMs:   num(raw, "avg_processing_time") * 1000,
		Units:   firstOr(str(raw, "time_units"), "hours"),
	}
	if d.Queries > 0 {
		d.BlockedPct = d.Blocked / d.Queries * 100
	}
	series := func(k string) []float64 {
		arr, _ := raw[k].([]any)
		out := make([]float64, len(arr))
		for i, v := range arr {
			if f, ok := v.(float64); ok {
				out[i] = f
			}
		}
		return out
	}
	q, b := series("dns_queries"), series("blocked_filtering")
	for i := range q {
		p := DNSPoint{Queries: q[i]}
		if i < len(b) {
			p.Blocked = b[i]
		}
		d.Series = append(d.Series, p)
	}
	d.Domains = topList(raw["top_queried_domains"], 10)
	d.BlockedTop = topList(raw["top_blocked_domains"], 10)
	for _, c := range topList(raw["top_clients"], 100) {
		d.Clients = append(d.Clients, DNSPeer{IP: c.Name, Name: c.Name, Queries: float64(c.N)})
	}
	return d
}

// topList reads AdGuard's [{"name": count}, …] lists.
func topList(v any, limit int) []Count {
	arr, _ := v.([]any)
	var out []Count
	for _, e := range arr {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		for k, n := range m {
			if f, ok := n.(float64); ok {
				out = append(out, Count{Name: k, N: int(f)})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].N > out[j].N })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// matchDNSClients names AdGuard's top clients after the UniFi clients with
// the same IP, and gives each UniFi client its DNS query count.
func matchDNSClients(d *DNS, clients []Client) {
	byIP := map[string]int{}
	for i, c := range clients {
		if c.IP != "" {
			byIP[c.IP] = i
		}
	}
	for i := range d.Clients {
		if j, ok := byIP[d.Clients[i].IP]; ok {
			d.Clients[i].Name, d.Clients[i].MAC = clients[j].Name, clients[j].MAC
			clients[j].DNSQueries = d.Clients[i].Queries
		}
	}
}
