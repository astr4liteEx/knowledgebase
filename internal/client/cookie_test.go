package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidateCookieHeader(t *testing.T) {
	secret := strings.Repeat("s", 24)
	header := "proxy_session=" + secret + "; access=one==; access=two"
	for _, input := range []string{header, " Cookie: " + header + "\n"} {
		got, err := ValidateCookieHeader(input)
		if err != nil || got != header {
			t.Fatalf("valid cookies rejected: %v", err)
		}
	}
	if got, err := ValidateCookieHeader(""); err != nil || got != "" {
		t.Fatalf("optional cookies = %q, %v", got, err)
	}
	for _, input := range []string{
		"Cookie: ",
		"proxy_session=" + secret + "\r\nInjected: value",
		"proxy_session=" + secret + "; missing-equals",
		"bad name=" + secret,
		"proxy_session=" + secret + "\x00",
		"proxy_session=" + strings.Repeat("x", MaxCookieHeader),
	} {
		got, err := ValidateCookieHeader(input)
		if err == nil || got != "" || strings.Contains(err.Error(), secret) {
			t.Fatalf("unsafe cookies accepted or disclosed: %v", err)
		}
	}
}

func TestProxyCookiesOnRequestsAndLive(t *testing.T) {
	secret := strings.Repeat("s", 24)
	header := "proxy_session=" + secret + "; access=one=="
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		auth := "Bearer " + testToken
		if r.URL.Path == "/api/v1/public" {
			auth = ""
		}
		if r.Header.Get("Cookie") != header || r.Header.Get("Authorization") != auth {
			t.Error("request did not carry both credentials")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/api/v1/live" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: ready\ndata: {}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	c, err := New(Options{URL: srv.URL, Token: testToken, Cookie: header})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), "/entries", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Post(context.Background(), "/changes", map[string]string{"message": "example"}, nil); err != nil {
		t.Fatal(err)
	}
	stream, err := c.Live(context.Background(), "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if event, err := stream.Next(); err != nil || event.Name != "ready" {
		t.Fatalf("live event = %+v, %v", event, err)
	}
	// Public info still needs the proxy cookie, even without a knowledgebase token.
	anonymous, err := New(Options{URL: srv.URL, Cookie: header})
	if err != nil {
		t.Fatal(err)
	}
	if err := anonymous.Get(context.Background(), "/public", nil, nil); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 4 {
		t.Fatalf("got %d requests", calls.Load())
	}
}

func TestProxyCookiesNeverFollowRedirects(t *testing.T) {
	var reached atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Store(true)
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
	}))
	defer srv.Close()
	c, err := New(Options{URL: srv.URL, Token: testToken, Cookie: "session=" + strings.Repeat("x", 24)})
	if err != nil {
		t.Fatal(err)
	}
	var apiErr *Error
	if err := c.Get(context.Background(), "/info", nil, nil); !errors.As(err, &apiErr) || apiErr.Status != http.StatusFound {
		t.Fatalf("redirect response: %v", err)
	}
	if _, err := c.Live(context.Background(), "", time.Second); !errors.As(err, &apiErr) || apiErr.Status != http.StatusFound {
		t.Fatalf("live redirect response: %v", err)
	}
	if reached.Load() {
		t.Fatal("credentials followed a redirect")
	}
}

func TestProxyCookieErrorsDoNotDiscloseCredentials(t *testing.T) {
	value := strings.Repeat("s", 30)
	c, err := New(Options{URL: "http://example.test", Cookie: "proxy=" + value + "\r\nX: injected"})
	if err == nil || c != nil || strings.Contains(fmt.Sprint(err), value) {
		t.Fatalf("invalid cookie was not safely refused: %v", err)
	}
}

// TestAnswersFromAProxyPointAtItsCookie: an authenticating proxy that wants
// its session cookie redirects to its login page, or refuses without
// knowledgebase-server's error envelope. knowledgebase says so, names only the redirect's host,
// and exits 1; knowledgebase-server's own refusal is unchanged.
func TestAnswersFromAProxyPointAtItsCookie(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/unauthorized":
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
		case "/api/v1/forbidden":
			http.Error(w, "Forbidden", http.StatusForbidden)
		case "/api/v1/refused":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"auth","message":"the token is not valid"}}`)
		default:
			http.Redirect(w, r, "https://auth.example.test/auth/resource/example?state=login-state", http.StatusFound)
		}
	}))
	defer srv.Close()
	c, err := New(Options{URL: srv.URL, Token: testToken, Cookie: "proxy=" + strings.Repeat("x", 24)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, liveErr := c.Live(ctx, "", time.Second)
	for _, err := range []error{c.Get(ctx, "/entries", nil, nil), liveErr} {
		var apiErr *Error
		if !errors.As(err, &apiErr) || !apiErr.Proxy || apiErr.Code != "redirect" || apiErr.ExitCode() != 1 ||
			!strings.Contains(apiErr.Message, "redirected to auth.example.test") ||
			!strings.Contains(apiErr.Message, "knowledgebase server login --cookie") || strings.Contains(err.Error(), "login-state") {
			t.Fatalf("proxy redirect = %v", err)
		}
	}
	for path, code := range map[string]string{"/unauthorized": "auth", "/forbidden": "permission"} {
		var apiErr *Error
		err := c.Get(ctx, path, nil, nil)
		if !errors.As(err, &apiErr) || !apiErr.Proxy || apiErr.Code != code || apiErr.ExitCode() != 1 ||
			!strings.Contains(apiErr.Message, "not knowledgebase-server's answer") || !strings.Contains(apiErr.Message, "knowledgebase server login --cookie") {
			t.Fatalf("proxy refusal %s = %v", path, err)
		}
	}
	var apiErr *Error
	if err := c.Get(ctx, "/refused", nil, nil); !errors.As(err, &apiErr) || apiErr.Proxy || apiErr.Message != "the token is not valid" {
		t.Fatalf("knowledgebase-server's refusal = %v", err)
	}
}

func TestProxyErrorDoesNotEchoCookiesOrToken(t *testing.T) {
	value := strings.Repeat("s", 30)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/info":
			_, _ = fmt.Fprintf(w, `{"kind":%q,"schema_version":1,"api":1}`, value)
		case "/api/v1/live":
			w.Header().Set("Content-Type", "text/"+value)
			_, _ = io.WriteString(w, "not a stream")
		default:
			w.Header().Set("X-Request-ID", value)
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprintf(w, `{"error":{"code":"permission","message":"refused","problems":[`+
				`{"kind":"problem","path":"-","rule":"input","level":"error",`+
				`"message":%q,"x-detail":{"cookie":%q,"token":%q}}]}}`, value, value, testToken)
		}
	}))
	defer srv.Close()
	c, err := New(Options{URL: srv.URL, Token: testToken, Cookie: "proxy=" + value})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{
		c.Get(context.Background(), "/private", nil, nil),
		func() error { _, err := c.Info(context.Background()); return err }(),
		func() error { _, err := c.Live(context.Background(), "", time.Second); return err }(),
	} {
		if err == nil {
			t.Fatal("expected a server error")
		}
		data, _ := json.Marshal(err)
		if strings.Contains(err.Error()+string(data), value) || strings.Contains(err.Error()+string(data), testToken) {
			t.Fatal("server error disclosed credentials")
		}
	}
}
