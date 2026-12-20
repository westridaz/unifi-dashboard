package server

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/westridaz/unifi-dashboard/internal/collector"
	"github.com/westridaz/unifi-dashboard/internal/config"
)

var promLine = regexp.MustCompile(`^[a-z_][a-z0-9_]*(\{([a-z_]+="([^"\\]|\\.)*",?)*\})? -?[0-9.e+-]+$|^[a-z_]+(\{.*\})? (NaN|[+-]Inf)$`)

func TestMetricsFormat(t *testing.T) {
	col := collector.New(config.Config{Host: "http://127.0.0.1:1", User: "u", Password: "p"})
	rec := httptest.NewRecorder()
	metrics(col, true)(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `unifi_dashboard_info{version=`) {
		t.Fatalf("no info metric:\n%s", body)
	}
	for _, l := range strings.Split(strings.TrimSpace(body), "\n") {
		if strings.HasPrefix(l, "#") {
			continue
		}
		if !promLine.MatchString(l) {
			t.Errorf("not a valid Prometheus line: %q", l)
		}
	}
	if got := escLabel(`a "b" \ c`); got != `a \"b\" \\ c` {
		t.Errorf("escape %q", got)
	}
}
