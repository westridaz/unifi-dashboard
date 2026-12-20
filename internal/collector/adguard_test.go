package collector

import (
	"encoding/json"
	"testing"
)

func TestParseAdGuardStats(t *testing.T) {
	var raw map[string]any
	json.Unmarshal([]byte(`{"num_dns_queries":1000,"num_blocked_filtering":150,"num_replaced_safebrowsing":5,"num_replaced_parental":0,
		"avg_processing_time":0.012,"time_units":"hours","dns_queries":[10,20],"blocked_filtering":[1,2],
		"top_queried_domains":[{"a.com":50},{"b.com":70}],"top_blocked_domains":[{"ads.com":9}],
		"top_clients":[{"10.0.0.5":300},{"10.0.0.9":20}]}`), &raw)
	d := parseAdGuardStats(raw, "https://aa.lan")
	if d.Source != "aa.lan" || d.Blocked != 155 || d.BlockedPct != 15.5 || d.AvgMs != 12 {
		t.Fatalf("totals: %+v", d)
	}
	if len(d.Series) != 2 || d.Series[1] != (DNSPoint{20, 2}) {
		t.Fatalf("series: %+v", d.Series)
	}
	if d.Domains[0].Name != "b.com" || d.BlockedTop[0].N != 9 {
		t.Fatalf("tops: %+v %+v", d.Domains, d.BlockedTop)
	}
	clients := []Client{{Name: "Laptop", MAC: "aa:bb", IP: "10.0.0.5"}}
	matchDNSClients(d, clients)
	if d.Clients[0].Name != "Laptop" || d.Clients[0].MAC != "aa:bb" || clients[0].DNSQueries != 300 || d.Clients[1].Name != "10.0.0.9" {
		t.Fatalf("match: %+v %+v", d.Clients, clients)
	}
}
