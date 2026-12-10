package client

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// hasCredential checks text from a server or transport, not knowledgebase's own
// records. A proxy may echo the credentials it received in an error.
func (c *Client) hasCredential(text string) bool {
	for _, secret := range c.secrets {
		// A one-character cookie value should not make every ordinary word
		// containing that character look like an echoed credential.
		if (len(secret) < 4 && text == secret) || (len(secret) >= 4 && strings.Contains(text, secret)) {
			return true
		}
	}
	return false
}

func (c *Client) safeText(text string) string {
	if c.hasCredential(text) {
		return "[redacted]"
	}
	return text
}

func (c *Client) safeNetworkError(err error) error {
	if c.hasCredential(err.Error()) {
		return errors.New("request failed; credential details withheld")
	}
	return err
}

// safeServerError withholds an entire error envelope if any string or
// extension in it echoes credentials. Keeping only status and retry timing
// avoids leaking a secret through a problem, request ID or unknown member.
func (c *Client) safeServerError(e *Error) *Error {
	if len(c.secrets) == 0 {
		return e
	}
	fields := struct {
		Code      string
		Message   string
		RequestID string
		Problems  []domain.Problem
	}{e.Code, e.Message, e.RequestID, e.Problems}
	data, err := json.Marshal(fields)
	if err != nil {
		return c.withheldError(e)
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil || c.hasCredentialValue(value) {
		return c.withheldError(e)
	}
	return e
}

func (c *Client) hasCredentialValue(value any) bool {
	switch v := value.(type) {
	case string:
		return c.hasCredential(v)
	case []any:
		for _, item := range v {
			if c.hasCredentialValue(item) {
				return true
			}
		}
	case map[string]any:
		for key, item := range v {
			if c.hasCredential(key) || c.hasCredentialValue(item) {
				return true
			}
		}
	}
	return false
}

func (c *Client) withheldError(e *Error) *Error {
	return &Error{
		URL: e.URL, Status: e.Status, Code: "server",
		Message:    "server returned an error containing credentials; details withheld",
		RetryAfter: e.RetryAfter, Proxy: e.Proxy,
	}
}
