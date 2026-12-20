package collector

import (
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"time"
)

// logEntry is one line of the console's system log (Network 9+).
type logEntry struct {
	T      int64 // unix ms
	ID     string
	Key    string
	Cat    string
	Sev    string
	Msg    string
	Params map[string]any
}

const logWindow = 24 * time.Hour

// refreshLog fetches what's new in the system log since the last call and
// keeps 24 hours of it. It reads at most 30 pages of 100 per call.
func (col *Collector) refreshLog(ctx context.Context, now time.Time) error {
	from := now.Add(-logWindow).UnixMilli()
	if n := len(col.logCache); n > 0 && col.logCache[0].T > from {
		from = col.logCache[0].T // newest known; overlap is removed by id
	}
	seen := map[string]bool{}
	for _, e := range col.logCache {
		seen[e.ID] = true
	}
	var fresh []logEntry
	pages := 10 // a round only needs what's new
	if len(col.logCache) == 0 {
		pages = 100 // the first fetch reads the whole day
	}
	for page := 0; page < pages; page++ {
		raw, err := col.c.V2(ctx, "system-log/all", map[string]any{
			"timestampFrom": from, "timestampTo": now.UnixMilli(), "pageSize": 100, "pageNumber": page,
		})
		if err != nil {
			if page == 0 {
				return err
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
			e := logEntry{
				T: int64(num(d, "timestamp", "time")), ID: str(d, "id", "_id"), Key: str(d, "key"),
				Cat: str(d, "category"), Sev: str(d, "severity"), Params: obj(d, "parameters"),
			}
			if e.ID == "" {
				e.ID = e.Key + "@" + itoa(int(e.T))
			}
			if seen[e.ID] {
				continue
			}
			seen[e.ID] = true
			e.Msg = systemLogMessage(d, e.Key)
			fresh = append(fresh, e)
		}
		if len(p.Data) < 100 {
			break
		}
	}
	all := append(fresh, col.logCache...)
	sort.Slice(all, func(i, j int) bool { return all[i].T > all[j].T })
	cut := now.Add(-logWindow).UnixMilli()
	i := sort.Search(len(all), func(i int) bool { return all[i].T < cut })
	col.mu.Lock()
	col.logCache = all[:i]
	col.logOK = true
	col.mu.Unlock()
	return nil
}

// param returns a name for a system-log parameter: a client, device, IP …
func param(p map[string]any, keys ...string) (name, id string) {
	for _, k := range keys {
		switch v := p[k].(type) {
		case map[string]any:
			n := str(v, "name", "hostname", "display_name", "ip", "value", "id")
			if n != "" {
				return n, str(v, "id", "mac")
			}
		case string:
			if v != "" {
				return v, ""
			}
		}
	}
	return "", ""
}

// policyName finds the firewall policy of a block, whatever the parameter
// is called on this firmware, or from the sentence as a last resort.
func policyName(e logEntry) string {
	if n, _ := param(e.Params, "POLICY", "RULE", "FIREWALL_POLICY", "FIREWALL_RULE", "POLICY_NAME"); n != "" {
		return n
	}
	keys := make([]string, 0, len(e.Params))
	for k := range e.Params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		u := strings.ToUpper(k)
		if strings.Contains(u, "POLICY") || strings.Contains(u, "RULE") || strings.Contains(u, "FIREWALL") {
			if n, _ := param(e.Params, k); n != "" {
				return n
			}
		}
	}
	if m := policyInText.FindStringSubmatch(e.Msg); m != nil {
		return strings.TrimSpace(m[1])
	}
	return ""
}

var policyInText = regexp.MustCompile(`by the (.+?) (?:Firewall )?(?:Policy|Rule)\.?$`)

// Blocks sums up the firewall's blocked traffic of the last 24 hours.
type Blocks struct {
	Total    int        `json:"total"`
	Hourly   [24]int    `json:"hourly"` // oldest first, the last is this hour
	Clients  []Count    `json:"clients"`
	Policies []Count    `json:"policies"`
	Targets  []Count    `json:"targets"`
	Recent   []BlockHit `json:"recent"`
}

type Count struct {
	Name string `json:"name"`
	ID   string `json:"id,omitempty"` // a client's MAC, to link to it
	N    int    `json:"n"`
}

type BlockHit struct {
	Time   int64  `json:"time"`
	Client string `json:"client"`
	ID     string `json:"id,omitempty"`
	Target string `json:"target"`
	Policy string `json:"policy"`
}

func (col *Collector) blocks(now time.Time) Blocks {
	var b Blocks
	cl, po, tg := map[string]*Count{}, map[string]*Count{}, map[string]*Count{}
	add := func(m map[string]*Count, name, id string) {
		if name == "" {
			return
		}
		if m[name] == nil {
			m[name] = &Count{Name: name, ID: id}
		}
		m[name].N++
	}
	hourNow := now.Truncate(time.Hour)
	for _, e := range col.logCache {
		if !strings.HasPrefix(e.Key, "TRAFFIC_BLOCKED") {
			continue
		}
		b.Total++
		client, id := param(e.Params, "CLIENT", "SRC_CLIENT", "SRC_IP", "SOURCE")
		target, _ := param(e.Params, "DEVICE", "DST_CLIENT", "DESTINATION", "DST_IP", "DOMAIN", "TARGET")
		policy := policyName(e)
		add(cl, client, id)
		add(tg, target, "")
		add(po, policy, "")
		if h := int(hourNow.Sub(time.UnixMilli(e.T).Truncate(time.Hour)).Hours()); h >= 0 && h < 24 {
			b.Hourly[23-h]++
		}
		if len(b.Recent) < 25 {
			b.Recent = append(b.Recent, BlockHit{Time: e.T, Client: client, ID: id, Target: target, Policy: policy})
		}
	}
	top := func(m map[string]*Count) []Count {
		out := make([]Count, 0, len(m))
		for _, c := range m {
			out = append(out, *c)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].N != out[j].N {
				return out[i].N > out[j].N
			}
			return out[i].Name < out[j].Name
		})
		if len(out) > 8 {
			out = out[:8]
		}
		return out
	}
	b.Clients, b.Policies, b.Targets = top(cl), top(po), top(tg)
	return b
}

// ClientEvent is a system-log line about one client.
type ClientEvent struct {
	Time    int64  `json:"time"`
	Message string `json:"message"`
	Level   string `json:"level"`
}

// clientEvents returns the log lines that name this MAC, newest first.
func (col *Collector) clientEvents(mac string) []ClientEvent {
	mac = strings.ToLower(mac)
	var out []ClientEvent
	for _, e := range col.logCache {
		hit := false
		for _, v := range e.Params {
			if m, ok := v.(map[string]any); ok && strings.ToLower(str(m, "id", "mac")) == mac {
				hit = true
				break
			}
		}
		if hit {
			out = append(out, ClientEvent{Time: e.T, Message: e.Msg, Level: levelFromSeverity(e.Sev, e.Key)})
			if len(out) >= 50 {
				break
			}
		}
	}
	return out
}
