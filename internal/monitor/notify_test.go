package monitor

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestSendErrorHidesTelegramToken(t *testing.T) {
	const token = "123456:SECRET-token"
	t.Setenv("TG_TOKEN", token)
	t.Setenv("TG_CHAT", "42")
	// Fail the request before it leaves the machine.
	old := http.DefaultTransport
	http.DefaultTransport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("dial blocked in test")
	}}
	defer func() { http.DefaultTransport = old }()
	err := Send(context.Background(), Provider{Type: "telegram", TokenEnv: "TG_TOKEN", ChatIDEnv: "TG_CHAT"}, "hi")
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "api.telegram.org") {
		t.Fatalf("error leaks the URL: %v", err)
	}
	if !strings.Contains(err.Error(), "dial blocked in test") {
		t.Fatalf("error lost its cause: %v", err)
	}
}

func TestRedactURLs(t *testing.T) {
	in := `Post "https://api.telegram.org/bot123:abc/sendMessage": dial tcp: timeout; hook https://hooks.example.com/T0/B1/xyz failed`
	got := RedactURLs(in)
	if strings.Contains(got, "abc") || strings.Contains(got, "xyz") || strings.Count(got, "<url>") != 2 {
		t.Fatalf("got %q", got)
	}
	if RedactURLs("notification HTTP 500") != "notification HTTP 500" {
		t.Fatal("plain text should be unchanged")
	}
	var ue error = &url.Error{Op: "Post", URL: "https://x/bot1:secret/send", Err: errors.New("boom")}
	if got := withoutURL(ue).Error(); strings.Contains(got, "secret") {
		t.Fatalf("withoutURL: %q", got)
	}
}
