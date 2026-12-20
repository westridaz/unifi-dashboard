package collector

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ProbeResult describes what one endpoint returned: status and field names
// only, never values, so it is safe to show.
type ProbeResult struct {
	Path   string   `json:"path"`
	Method string   `json:"method"`
	Status string   `json:"status"`
	Rows   int      `json:"rows"`
	Fields []string `json:"fields,omitempty"`
}

// Probe tries the endpoints that differ between Network versions, so the
// right ones can be picked for a given console.
func (col *Collector) Probe(ctx context.Context) []ProbeResult {
	if !col.c.HasUser() {
		return []ProbeResult{{Path: "-", Status: "needs UNIFI_USER"}}
	}
	now := time.Now()
	day := map[string]any{"start": now.Add(-24 * time.Hour).UnixMilli(), "end": now.UnixMilli()}
	week := map[string]any{"start": now.Add(-7 * 24 * time.Hour).UnixMilli(), "end": now.UnixMilli(), "_limit": 50}
	logBody := map[string]any{"timestampFrom": now.Add(-7 * 24 * time.Hour).UnixMilli(), "timestampTo": now.UnixMilli(), "pageSize": 50, "pageNumber": 0}
	with := func(m map[string]any, kv ...any) map[string]any {
		out := map[string]any{}
		for k, v := range m {
			out[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			out[kv[i].(string)] = kv[i+1]
		}
		return out
	}
	type try struct {
		v2   bool
		path string
		body any
	}
	tries := []try{
		{false, "stat/ips/event", week},
		{false, "stat/report/archive.speedtest", with(week, "attrs", []string{"xput_download", "xput_upload", "latency", "time"})},
		{false, "stat/report/5minutes.site", with(day, "attrs", []string{"time", "wan-rx_bytes", "wan-tx_bytes", "bytes"})},
		{false, "stat/report/5minutes.gw", with(day, "attrs", []string{"time", "wan-rx_bytes", "wan-tx_bytes"})},
		{false, "stat/report/hourly.site", with(day, "attrs", []string{"time", "wan-rx_bytes", "wan-tx_bytes"})},
		{false, "stat/sitedpi", map[string]any{"type": "by_cat"}},
		{false, "stat/sitedpi", map[string]any{"type": "by_app"}},
		{false, "stat/stadpi", map[string]any{"type": "by_cat"}},
		{false, "stat/dpi", nil},
		{true, "traffic?start=" + itoa64(day["start"]) + "&end=" + itoa64(day["end"]) + "&includeUnidentified=true", nil},
		{true, "traffic-flows", with(day, "pageSize", 50, "pageNumber", 0)},
		{true, "system-log/all", logBody},
		{true, "system-log/threat-alert", logBody},
		{true, "system-log/security-detection", logBody},
		{true, "system-log/critical", logBody},
		{true, "system-log/triggers", logBody},
		{true, "system-log/device-alert", logBody},
		{true, "insights/threats", logBody},
		{true, "threat-management/alerts", logBody},
	}
	var out []ProbeResult
	for _, t := range tries {
		r := ProbeResult{Path: t.path, Method: "GET"}
		if t.body != nil {
			r.Method = "POST"
		}
		if t.v2 {
			r.Path = "v2/" + t.path
			raw, err := col.c.V2(ctx, t.path, t.body)
			if err != nil {
				r.Status = shortErr(err)
			} else {
				r.Status = "ok"
				r.Rows, r.Fields = describe(raw)
			}
		} else {
			data, err := col.c.Legacy(ctx, t.path, t.body)
			if err != nil {
				r.Status = shortErr(err)
			} else {
				r.Status = "ok"
				r.Rows = len(data)
				if len(data) > 0 {
					r.Fields = fieldNames(data[0])
				}
			}
		}
		out = append(out, r)
	}
	// Where the system log keeps security entries: categories and keys seen.
	if raw, err := col.c.V2(ctx, "system-log/all", logBody); err == nil {
		var page struct {
			Data []map[string]any `json:"data"`
		}
		if json.Unmarshal(raw, &page) == nil {
			seen := map[string]int{}
			shown := false
			for _, d := range page.Data {
				seen[str(d, "category")+" / "+str(d, "key")]++
				if !shown && strings.Contains(strings.ToUpper(str(d, "key")), "THREAT") {
					shown = true
					f := append(fieldNames(d), "message_raw="+str(d, "message_raw"), "title_raw="+str(d, "title_raw"), "severity="+str(d, "severity"),
						"event="+str(d, "event"), "subcategory="+str(d, "subcategory"), "type="+str(d, "type"), "status="+str(d, "status"))
					if t, ok := d["target"].(string); ok {
						f = append(f, "target(kind)="+strings.SplitN(t, ":", 2)[0])
					}
					out = append(out, ProbeResult{Path: "threat entry shape", Status: "info", Fields: f})
				}
			}
			var ks []string
			for k, n := range seen {
				ks = append(ks, k+" ×"+itoa(n))
			}
			sort.Strings(ks)
			out = append(out, ProbeResult{Path: "system-log/all categories", Status: "info", Rows: len(page.Data), Fields: ks})
		}
	}
	// Does v2/traffic honour the time range, and in which unit?
	total := func(q string) string {
		raw, err := col.c.V2(ctx, q, nil)
		if err != nil {
			return shortErr(err)
		}
		var b map[string]any
		if json.Unmarshal(raw, &b) != nil {
			return "not JSON"
		}
		sum := 0.0
		for _, a := range list(b, "total_usage_by_app") {
			sum += num(a, "total_bytes")
		}
		return strconv.FormatFloat(sum/1e9, 'f', 1, 64) + " GB"
	}
	ms := func(d time.Duration) string { return strconv.FormatInt(now.Add(-d).UnixMilli(), 10) }
	sec := func(d time.Duration) string { return strconv.FormatInt(now.Add(-d).Unix(), 10) }
	out = append(out, ProbeResult{Path: "traffic totals", Status: "info", Fields: []string{
		"1h ms=" + total("traffic?start="+ms(time.Hour)+"&end="+ms(0)+"&includeUnidentified=true"),
		"24h ms=" + total("traffic?start="+ms(24*time.Hour)+"&end="+ms(0)+"&includeUnidentified=true"),
		"7d ms=" + total("traffic?start="+ms(7*24*time.Hour)+"&end="+ms(0)+"&includeUnidentified=true"),
		"24h sec=" + total("traffic?start="+sec(24*time.Hour)+"&end="+sec(0)+"&includeUnidentified=true"),
		"no range=" + total("traffic?includeUnidentified=true"),
	}})
	return out
}

func describe(raw []byte) (int, []string) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return 0, []string{"(not JSON)"}
	}
	switch t := v.(type) {
	case []any:
		if len(t) > 0 {
			if m, ok := t[0].(map[string]any); ok {
				return len(t), fieldNames(m)
			}
		}
		return len(t), nil
	case map[string]any:
		for _, k := range []string{"data", "items", "content", "results"} {
			if arr, ok := t[k].([]any); ok {
				f := []string{"[" + k + "]"}
				if len(arr) > 0 {
					if m, ok := arr[0].(map[string]any); ok {
						f = append(f, fieldNames(m)...)
					}
				}
				return len(arr), f
			}
		}
		return 1, fieldNames(t)
	}
	return 0, nil
}

func fieldNames(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		switch vv := v.(type) {
		case map[string]any:
			out = append(out, k+"{"+strings.Join(fieldNames(vv), ",")+"}")
		case []any:
			if len(vv) > 0 {
				if mm, ok := vv[0].(map[string]any); ok {
					out = append(out, k+"[{"+strings.Join(fieldNames(mm), ",")+"}]")
					continue
				}
			}
			out = append(out, k+"[]")
		default:
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func shortErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i > 0 && strings.Contains(s, "/proxy/") {
		s = s[i+2:]
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

func itoa64(v any) string {
	if n, ok := v.(int64); ok {
		return strconv.FormatInt(n, 10)
	}
	return ""
}
