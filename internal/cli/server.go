package cli

import (
	"errors"
	"net/http"

	"github.com/astr4liteEx/knowledgebase/internal/client"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// Client builds an API client from the settings. Proxy cookies are used
// even without a knowledgebase token, because a proxy may protect the public info API.
func (c *Context) Client(auth bool) (*client.Client, error) {
	cfg, err := c.Config()
	if err != nil {
		return nil, err
	}
	serverURL, err := cfg.ServerURL()
	if err != nil {
		return nil, err
	}
	token := ""
	if auth {
		if token, err = cfg.Token(); err != nil {
			return nil, err
		}
	}
	cookies, err := cfg.Cookies(serverURL)
	if err != nil {
		return nil, err
	}
	return client.New(client.Options{
		URL: serverURL, Token: token, Cookie: cookies, Timeout: cfg.Timeout(),
		CAFile:     cfg.Get("server.ca_file"),
		RetryReads: cfg.Get("network.retry_reads") == "true",
	})
}

// Report shows an error from talking to the server and returns its exit
// code (.design/09-api.md): an answer about the request or the data is a
// problem and 1; a rate limit, a server error or no answer at all is one
// stderr line and 3.
func (c *Context) Report(err error) int {
	var apiErr *client.Error
	if !errors.As(err, &apiErr) {
		c.Diag.Errorf("%v", err)
		return ExitFailed
	}
	if apiErr.ExitCode() != ExitProblems {
		c.Diag.Errorf("%v", apiErr)
		return apiErr.ExitCode()
	}
	if len(apiErr.Problems) == 0 {
		msg := apiErr.Message
		if apiErr.RequestID != "" {
			msg += " (request " + apiErr.RequestID + ")"
		}
		// A proxy's refusal already says what to do; the token was not asked.
		if apiErr.Status == http.StatusUnauthorized && c.Cmd.Name != "server login" && !apiErr.Proxy {
			msg += "; log in again with knowledgebase server login, or check KNOWLEDGEBASE_TOKEN"
		}
		path := apiErr.URL
		if path == "" {
			path = "-"
		}
		c.Problem(domain.Problem{Path: path, Rule: apiErr.Code, Level: domain.LevelError, Message: msg})
		return ExitProblems
	}
	for _, p := range apiErr.Problems {
		if p.Path == "" {
			p.Path = "-"
		}
		c.Problem(p)
	}
	return ExitProblems
}
