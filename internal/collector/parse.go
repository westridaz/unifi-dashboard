package collector

import (
	"strconv"
	"strings"
)

// The legacy API returns loosely typed JSON (numbers as strings, fields that
// come and go between versions), so values are read through these helpers.

func num(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return v
		case int:
			return float64(v)
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				return f
			}
		case bool:
			if v {
				return 1
			}
			return 0
		}
	}
	return 0
}

func has(m map[string]any, k string) bool { _, ok := m[k]; return ok }

func str(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if v != "" {
				return v
			}
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	return ""
}

func boolean(m map[string]any, k string) bool {
	switch v := m[k].(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case string:
		return v == "true" || v == "1"
	}
	return false
}

func obj(m map[string]any, k string) map[string]any {
	if v, ok := m[k].(map[string]any); ok {
		return v
	}
	return map[string]any{}
}

func list(m map[string]any, k string) []map[string]any {
	arr, _ := m[k].([]any)
	out := make([]map[string]any, 0, len(arr))
	for _, a := range arr {
		if mm, ok := a.(map[string]any); ok {
			out = append(out, mm)
		}
	}
	return out
}

func deviceType(t string) string {
	if lt := strings.ToLower(t); strings.Contains(lt, "lte") || strings.Contains(lt, "5g") {
		return "lte"
	}
	switch t {
	case "udm", "ugw", "uxg", "ucg", "gateway":
		return "gateway"
	case "usw", "switch":
		return "switch"
	case "uap", "ap", "accessPoint":
		return "ap"
	}
	return "other"
}

func band(radio string) string {
	switch radio {
	case "ng":
		return "2.4 GHz"
	case "na":
		return "5 GHz"
	case "6e":
		return "6 GHz"
	}
	return ""
}

func wifiGen(proto string) string {
	switch proto {
	case "be":
		return "Wi-Fi 7"
	case "ax":
		return "Wi-Fi 6"
	case "ac":
		return "Wi-Fi 5"
	case "n":
		return "Wi-Fi 4"
	}
	return ""
}

func join(parts ...string) string {
	out := parts[:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " · ")
}

// Traffic identification categories (stat/sitedpi by_cat).
var dpiCategories = map[int]string{
	0: "Instant messaging", 1: "Peer-to-peer", 3: "File transfer", 4: "Streaming media",
	5: "Mail & collaboration", 6: "Voice over IP", 7: "Database", 8: "Games",
	9: "Network management", 10: "Remote access", 11: "Proxies & tunnels", 12: "Stock market",
	13: "Web", 14: "Security updates", 15: "Web IM", 17: "Business", 18: "Network protocols",
	19: "Network protocols", 20: "Network protocols", 23: "Private protocols", 24: "Social networks",
	255: "Unknown",
}
