package unifi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLoginBacksOff(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c := New(srv.URL, "default", "", "u", "p", false)
	for i := 0; i < 5; i++ {
		_, err := c.Legacy(context.Background(), "stat/health", nil)
		if err == nil || !strings.Contains(err.Error(), "rate-limited") {
			t.Fatalf("want rate-limited error, got %v", err)
		}
	}
	if calls != 1 {
		t.Fatalf("console was asked to log in %d times, want 1", calls)
	}
}
