// Package client is knowledgebase's HTTP client for knowledgebase-server's /api/v1: bearer
// authentication, a user agent, timeouts, the error envelope decoded into
// problems, and the server's request ID in every error. Writes are never
// retried; a read is retried once only when the settings ask for it. The
// token is sent in a header and never appears in an error. See
// .design/09-api.md.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/version"
)

// Options configure a client.
type Options struct {
	// URL is the server's base URL, without /api/v1.
	URL string
	// Token is the bearer token; empty for unauthenticated calls.
	Token string
	// Cookie is an optional Cookie request header for an authenticating proxy.
	Cookie string
	// Timeout bounds one request; zero is 30 seconds.
	Timeout time.Duration
	// CAFile is a PEM bundle of extra roots for the server's certificate.
	CAFile string
	// RetryReads retries a failed GET once.
	RetryReads bool
	// Transport replaces the HTTP transport, for tests.
	Transport http.RoundTripper
}

// Client calls one knowledgebase-server.
type Client struct {
	base    *url.URL
	token   string
	cookie  string
	secrets []string
	http    *http.Client
	ua      string
	retry   bool
	timeout time.Duration
}

// maxResponse caps a response body; a full sync batch is the largest.
const maxResponse = 256 << 20

// retryDelay is the pause before a read's one retry.
var retryDelay = 500 * time.Millisecond

// New builds a client.
func New(opts Options) (*Client, error) {
	base, err := url.Parse(strings.TrimRight(opts.URL, "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("server URL %q is not an http or https URL", opts.URL)
	}
	cookie, err := ValidateCookieHeader(opts.Cookie)
	if err != nil {
		return nil, err
	}
	var secrets []string
	if opts.Token != "" {
		secrets = append(secrets, opts.Token)
	}
	if cookie != "" {
		secrets = append(secrets, cookie)
		cookies, _ := http.ParseCookie(cookie) // ValidateCookieHeader checked it.
		for _, item := range cookies {
			if item.Value != "" {
				secrets = append(secrets, item.Value)
			}
		}
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	transport := opts.Transport
	if transport == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		if opts.CAFile != "" {
			pem, err := os.ReadFile(opts.CAFile)
			if err != nil {
				return nil, fmt.Errorf("server.ca_file: %w", err)
			}
			pool, err := x509.SystemCertPool()
			if err != nil || pool == nil {
				pool = x509.NewCertPool()
			}
			if !pool.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("server.ca_file %s holds no PEM certificate", opts.CAFile)
			}
			t.TLSClientConfig.RootCAs = pool
		}
		transport = t
	}
	return &Client{
		base:    base,
		token:   opts.Token,
		cookie:  cookie,
		secrets: secrets,
		http: &http.Client{
			Timeout:   timeout,
			Transport: transport,
			// A redirect could carry the bearer token to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		ua:      fmt.Sprintf("knowledgebase/%s (%s; %s)", version.Get(), runtime.GOOS, runtime.GOARCH),
		retry:   opts.RetryReads,
		timeout: timeout,
	}, nil
}

// BaseURL is the server's URL.
func (c *Client) BaseURL() string { return c.base.String() }

// Path joins escaped segments into an API path: Path("entries", id).
func Path(segments ...string) string {
	escaped := make([]string, len(segments))
	for i, s := range segments {
		escaped[i] = url.PathEscape(s)
	}
	return "/" + strings.Join(escaped, "/")
}

// Error is a non-2xx answer from the server.
type Error struct {
	// URL is the server's base URL, for messages; never a request URL,
	// which could carry a query.
	URL        string
	Status     int
	Code       string
	Message    string
	RequestID  string
	Problems   []domain.Problem
	RetryAfter time.Duration
	// Proxy marks a redirect or refusal without knowledgebase-server's error envelope:
	// something in front of the server, such as an authenticating proxy,
	// answered instead. Its message points at the proxy cookie, not the
	// token.
	Proxy bool
}

func (e *Error) Error() string {
	msg := fmt.Sprintf("server answered %d %s: %s", e.Status, e.Code, e.Message)
	if e.RetryAfter > 0 {
		msg += fmt.Sprintf("; retry after %s", e.RetryAfter)
	}
	if e.RequestID != "" {
		msg += " (request " + e.RequestID + ")"
	}
	return msg
}

// ExitCode maps the answer to knowledgebase's exit code (.design/09-api.md): a
// problem in the request or the data is 1, a request the server calls
// malformed (400 usage) is 2, and rate limits, server errors and
// unavailability are 3. A proxy's redirect or refusal is 1, like a refused
// token: retrying with the same credentials cannot help.
func (e *Error) ExitCode() int {
	switch {
	case e.Status == http.StatusTooManyRequests, e.Status >= 500:
		return 3
	case e.Status == http.StatusBadRequest && e.Code == api.CodeUsage:
		return 2
	case e.Status >= 400, e.Proxy:
		return 1
	}
	return 3
}

// NotFound reports whether err is the server's 404: no such entry, type or
// key definition.
func NotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// NetError is a request that got no answer: the server is unreachable, the
// connection failed or the time ran out. Its exit code is 3.
type NetError struct {
	URL string
	Err error
}

func (e *NetError) Error() string {
	return fmt.Sprintf("cannot reach %s: %v; check the server, or use --offline to read the cache", e.URL, e.Err)
}

func (e *NetError) Unwrap() error { return e.Err }

// Get reads path (under /api/v1) into out.
func (c *Client) Get(ctx context.Context, path string, query url.Values, out any) error {
	return c.Do(ctx, http.MethodGet, path, query, nil, out)
}

// Post sends body to path and reads the answer into out.
func (c *Client) Post(ctx context.Context, path string, body, out any) error {
	return c.Do(ctx, http.MethodPost, path, nil, body, out)
}

// Put sends body to path and reads the answer into out.
func (c *Client) Put(ctx context.Context, path string, body, out any) error {
	return c.Do(ctx, http.MethodPut, path, nil, body, out)
}

// Delete deletes path.
func (c *Client) Delete(ctx context.Context, path string) error {
	return c.Do(ctx, http.MethodDelete, path, nil, nil, nil)
}

// Do sends one request to /api/v1<path>. body, when not nil, is sent as
// JSON; out, when not nil, receives the JSON answer.
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
	}
	err := c.once(ctx, method, path, query, payload, out)
	if method == http.MethodGet && c.retry && retryable(err) {
		select {
		case <-time.After(retryDelay):
		case <-ctx.Done():
			return err
		}
		err = c.once(ctx, method, path, query, payload, out)
	}
	return err
}

func retryable(err error) bool {
	var netErr *NetError
	if errors.As(err, &netErr) {
		return true
	}
	var apiErr *Error
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
	}
	return false
}

// endpoint is the URL of /api/v1<path>. Paths come from Path, so their
// segments are already escaped.
func (c *Client) endpoint(path string, query url.Values) string {
	s := strings.TrimRight(c.base.String(), "/") + "/api/v1" + path
	if len(query) > 0 {
		s += "?" + query.Encode()
	}
	return s
}

func (c *Client) once(ctx context.Context, method, path string, query url.Values, payload []byte, out any) error {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint(path, query), body)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.ua)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.credentials(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return &NetError{URL: c.base.String(), Err: c.safeNetworkError(cleanURLError(err))}
	}
	defer resp.Body.Close()
	limited := io.LimitReader(resp.Body, maxResponse+1)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		e := decodeError(resp, limited)
		e.URL = c.base.String()
		return c.safeServerError(e)
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, limited)
		return nil
	}
	data, err := io.ReadAll(limited)
	if err != nil {
		return &NetError{URL: c.base.String(), Err: err}
	}
	if len(data) > maxResponse {
		return fmt.Errorf("server answer is larger than %d bytes", maxResponse)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("server answer is not the expected JSON: %w", err)
	}
	return nil
}

// credentials adds both the knowledgebase token and any proxy cookies. Redirects are
// disabled, so neither can follow a response to another origin.
func (c *Client) credentials(req *http.Request) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
}

// cleanURLError drops the URL from a transport error; NetError names the
// server once.
func cleanURLError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

func decodeError(resp *http.Response, body io.Reader) *Error {
	e := &Error{Status: resp.StatusCode, RequestID: resp.Header.Get("X-Request-ID")}
	if s := resp.Header.Get("Retry-After"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 {
			e.RetryAfter = time.Duration(n) * time.Second
		}
	}
	data, _ := io.ReadAll(io.LimitReader(body, 1<<20))
	var envelope api.ErrorResponse
	if json.Unmarshal(data, &envelope) == nil && envelope.Error.Code != "" {
		e.Code, e.Message, e.Problems = envelope.Error.Code, envelope.Error.Message, envelope.Error.Problems
		if envelope.Error.RequestID != "" {
			e.RequestID = envelope.Error.RequestID
		}
		return e
	}
	e.Code = "server"
	if resp.StatusCode < 500 {
		e.Code = "input"
	}
	e.Message = strings.ToLower(http.StatusText(resp.StatusCode))
	// knowledgebase-server answers every API error with its envelope, so a bare
	// redirect or refusal came from something in front of it. An
	// authenticating proxy, such as Pangolin, sends a request without a
	// valid session cookie to its login page, or refuses it.
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		e.Code, e.Proxy = "redirect", true
		e.Message = "redirected"
		if loc, err := resp.Location(); err == nil && loc.Host != "" {
			// The host only: the rest of a login URL can carry state.
			e.Message += " to " + loc.Host
		}
		e.Message += ", which knowledgebase does not follow: " + proxyHint
	case http.StatusUnauthorized, http.StatusProxyAuthRequired:
		e.Code, e.Proxy = api.CodeAuth, true
		e.Message += " (not knowledgebase-server's answer): " + proxyHint
	case http.StatusForbidden:
		e.Code, e.Proxy = api.CodePermission, true
		e.Message += " (not knowledgebase-server's answer): " + proxyHint
	}
	return e
}

// proxyHint ends the message of an answer that came from a proxy in front
// of knowledgebase-server rather than from knowledgebase-server.
const proxyHint = "an authenticating proxy in front of knowledgebase-server may want its session cookie; see knowledgebase server login --cookie"

// Info reads /api/v1/info and refuses a server whose API or record schema
// this client does not know, rather than guessing.
func (c *Client) Info(ctx context.Context) (*domain.ServerInfo, error) {
	var info domain.ServerInfo
	if err := c.Get(ctx, "/info", nil, &info); err != nil {
		return nil, err
	}
	if info.Kind != domain.KindServerInfo {
		return nil, fmt.Errorf("%s is not a knowledgebase-server (its /api/v1/info has kind %q)", c.base, c.safeText(info.Kind))
	}
	if info.API != api.Version {
		return nil, fmt.Errorf("%s speaks API %d; this knowledgebase speaks %d: upgrade the one that is older", c.base, info.API, api.Version)
	}
	if err := domain.CheckSchemaVersion(info.Kind, info.SchemaVersion); err != nil {
		return nil, fmt.Errorf("%s: %w", c.base, err)
	}
	return &info, nil
}

// Me reads the authenticated token's name, role and scopes.
func (c *Client) Me(ctx context.Context) (*api.MeResponse, error) {
	var me api.MeResponse
	if err := c.Get(ctx, "/me", nil, &me); err != nil {
		return nil, err
	}
	return &me, nil
}
