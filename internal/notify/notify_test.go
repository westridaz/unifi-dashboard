package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type req struct {
	path   string
	header http.Header
	body   string
}

func capture(t *testing.T) (*httptest.Server, *[]req) {
	var got []req
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, req{r.URL.Path, r.Header.Clone(), string(b)})
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

var msg = Message{Event: "failover", Level: Alert, Title: "Internet switched to LTE backup", Body: "Traffic now goes over the mobile backup (Mobile Co).", URL: "http://dash:8082"}

func TestNtfy(t *testing.T) {
	srv, got := capture(t)
	if err := (Ntfy{URL: srv.URL + "/unifi", Token: "tk"}).Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	r := (*got)[0]
	if r.path != "/unifi" || r.body != msg.Body || r.header.Get("Title") != msg.Title || r.header.Get("Priority") != "high" ||
		r.header.Get("Authorization") != "Bearer tk" || r.header.Get("Click") != msg.URL {
		t.Fatalf("%+v", r)
	}
}

func TestTelegram(t *testing.T) {
	srv, got := capture(t)
	telegramAPI = srv.URL
	if err := (Telegram{Token: "123:abc", Chat: "-100"}).Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	r := (*got)[0]
	var p map[string]any
	json.Unmarshal([]byte(r.body), &p)
	if r.path != "/bot123:abc/sendMessage" || p["chat_id"] != "-100" || p["parse_mode"] != "HTML" || !strings.Contains(p["text"].(string), "<b>Internet switched to LTE backup</b>") {
		t.Fatalf("%+v", r)
	}
}

func TestAppriseAndWebhook(t *testing.T) {
	srv, got := capture(t)
	if err := (Apprise{URL: srv.URL + "/notify/home", Tag: "net"}).Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	var p map[string]any
	json.Unmarshal([]byte((*got)[0].body), &p)
	if (*got)[0].path != "/notify/home" || p["type"] != "failure" || p["title"] != msg.Title || p["tag"] != "net" || p["urls"] != nil {
		t.Fatalf("apprise %+v", p)
	}
	if err := (Webhook{URL: srv.URL + "/hook"}).Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	var m Message
	json.Unmarshal([]byte((*got)[1].body), &m)
	if m != msg {
		t.Fatalf("webhook %+v", m)
	}
}

func TestErrorsAreReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized topic", http.StatusForbidden)
	}))
	defer srv.Close()
	err := (Ntfy{URL: srv.URL}).Send(context.Background(), msg)
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("got %v", err)
	}
}
