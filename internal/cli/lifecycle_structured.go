package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"unicode/utf8"

	"github.com/astr4liteEx/kb/internal/api"
	"github.com/astr4liteEx/kb/internal/client"
	"github.com/astr4liteEx/kb/internal/domain"
	"github.com/astr4liteEx/kb/internal/lifecycle"
)

// decodeLifecycleQuery rejects duplicate keys as well as unrecognised fields.
// It returns an ID only when it can be recovered unambiguously from valid JSON.
func decodeLifecycleQuery(line []byte) (domain.LifecycleQuery, *string, error) {
	var q domain.LifecycleQuery
	if !utf8.Valid(line) {
		return q, nil, errors.New("query must be valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	first, err := dec.Token()
	if err != nil || first != json.Delim('{') {
		return q, nil, errors.New("query must be a JSON object")
	}
	fields := map[string]json.RawMessage{}
	duplicate := false
	idDuplicate := false
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return q, nil, errors.New("malformed query JSON")
		}
		key, ok := t.(string)
		if !ok {
			return q, nil, errors.New("malformed query JSON")
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return q, nil, errors.New("malformed query JSON")
		}
		if _, exists := fields[key]; exists {
			duplicate = true
			idDuplicate = idDuplicate || key == "id"
		}
		fields[key] = value
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return q, nil, errors.New("malformed query JSON")
	}
	if _, err := dec.Token(); err != io.EOF {
		return q, nil, errors.New("query line contains trailing JSON")
	}
	var id string
	var idPtr *string
	if !idDuplicate && json.Unmarshal(fields["id"], &id) == nil && id != "" && utf8.RuneCountInString(id) <= 256 && utf8.ValidString(id) {
		idPtr = &id
	}
	if duplicate {
		return q, idPtr, errors.New("duplicate query field")
	}
	for key := range fields {
		switch key {
		case "kind", "schema_version", "id", "type", "model", "product", "cpe", "version":
		default:
			return q, idPtr, errors.New("unexpected query field")
		}
	}
	if json.Unmarshal(line, &q) != nil || idPtr == nil {
		return q, idPtr, errors.New("query fields have invalid types or an invalid ID")
	}
	// Reject nulls: unmarshalling null into a Go string otherwise looks like
	// an absent field. Presence is significant for the allowlist below.
	for _, raw := range fields {
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return q, idPtr, errors.New("query fields cannot be null")
		}
	}
	if q.Kind != domain.KindLifecycleQuery || q.SchemaVersion != domain.SchemaVersion {
		return q, idPtr, errors.New("unsupported query kind or schema_version")
	}
	switch q.Type {
	case "hardware":
		if _, ok := fields["model"]; !ok || fields["product"] != nil || fields["cpe"] != nil || fields["version"] != nil {
			return q, idPtr, errors.New("hardware queries require only a model")
		}
		if _, err := lifecycle.ParseQuery(q.Model, ""); err != nil {
			return q, idPtr, err
		}
	case "software":
		if fields["model"] != nil {
			return q, idPtr, errors.New("software queries do not accept a model")
		}
		if (fields["product"] != nil && q.Product == "") || (fields["cpe"] != nil && q.CPE == "") {
			return q, idPtr, errors.New("an identifier, when present, cannot be empty")
		}
		if _, err := lifecycle.ParseSoftwareQuery(q.Product, q.CPE, q.Version); err != nil {
			return q, idPtr, err
		}
	default:
		return q, idPtr, errors.New("query type must be hardware or software")
	}
	return q, idPtr, nil
}

func runLifecycleStructured(c *Context) int {
	if len(c.Args) != 0 || c.Flags.Has("vendor") {
		return c.Usage("--queries-jsonl reads stdin and cannot be combined with model arguments or --vendor")
	}
	// Structured mode is always JSONL, including when stdout is a terminal.
	c.Out = newOutput(c.Env.Stdout, c.Env.stdoutStyle(), false)
	reader := bufio.NewReader(c.Env.Stdin)
	var cl *client.Client
	var clientErr error
	initialized := false
	failed, inputFailed, lineNo := false, false, 0
	for {
		line, tooLong, readErr := readLifecycleLine(reader)
		if readErr == io.EOF {
			break
		}
		lineNo++
		if readErr != nil {
			c.Problem(domain.Problem{Path: "-", Line: lineNo, Rule: domain.RuleInput, Level: domain.LevelError, Message: "cannot read query input"})
			inputFailed = true
			break
		}
		if tooLong {
			c.Problem(domain.Problem{Path: "-", Line: lineNo, Rule: domain.RuleLimit, Level: domain.LevelError, Message: "query line exceeds 16 MiB"})
			inputFailed = true
			answer := domain.LifecycleAnswer{Kind: domain.KindLifecycleAnswer, SchemaVersion: domain.SchemaVersion,
				LifecycleLookup: domain.LifecycleLookup{Outcome: "error"}}
			if err := c.Out.Record(answer); err != nil {
				return c.Fail(errors.New("cannot write lifecycle answer"))
			}
			if c.Out.Broken() {
				return ExitOK
			}
			continue
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		q, id, err := decodeLifecycleQuery(line)
		answer := domain.LifecycleAnswer{
			Kind: domain.KindLifecycleAnswer, SchemaVersion: domain.SchemaVersion, ID: id,
			LifecycleLookup: domain.LifecycleLookup{Outcome: "error"},
		}
		switch {
		case err != nil:
			c.Problem(domain.Problem{Path: "-", Line: lineNo, Rule: domain.RuleInput, Level: domain.LevelError, Message: err.Error()})
			inputFailed = true
		case c.Offline:
			c.Problem(domain.Problem{Path: "-", Line: lineNo, Rule: domain.RuleInput, Level: domain.LevelError, Message: "lifecycle lookups require the server; --offline is unavailable"})
			failed = true
		default:
			if !initialized {
				cl, clientErr = c.Client(true)
				initialized = true
			}
			if clientErr != nil {
				err = clientErr
			} else if q.Type == "hardware" {
				var response *api.LifecycleResponse
				response, err = c.lifecycle(cl, q.Model)
				if err == nil {
					answer.LifecycleLookup = structuredHardware(response)
				}
			} else {
				params := url.Values{"version": {q.Version}}
				if q.Product != "" {
					params.Set("product", q.Product)
				} else {
					params.Set("cpe", q.CPE)
				}
				err = cl.Get(c.Ctx, "/lifecycle/software", params, &answer.LifecycleLookup)
			}
			if err != nil {
				var apiErr *client.Error
				message := "lifecycle lookup failed; check the server and source configuration"
				if errors.As(err, &apiErr) && apiErr.Status == http.StatusBadRequest {
					message = "the server rejected the lifecycle query"
					inputFailed = true
				} else {
					failed = true
				}
				answer.LifecycleLookup = domain.LifecycleLookup{Outcome: "error"}
				c.Problem(domain.Problem{Path: "-", Line: lineNo, Rule: domain.RuleInput, Level: domain.LevelError, Message: message})
			} else {
				switch answer.Outcome {
				case "matched":
				case "ambiguous":
					c.Problem(domain.Problem{Path: "-", Line: lineNo, Rule: domain.RuleExists, Level: domain.LevelWarning, Message: "lifecycle match is ambiguous; candidates are not the asset's dates"})
				case "not-found":
					c.Problem(domain.Problem{Path: "-", Line: lineNo, Rule: domain.RuleExists, Level: domain.LevelWarning, Message: "no lifecycle record; this does not imply support"})
				default:
					answer.LifecycleLookup = domain.LifecycleLookup{Outcome: "error"}
					c.Problem(domain.Problem{Path: "-", Line: lineNo, Rule: domain.RuleInput, Level: domain.LevelError, Message: "server returned an invalid lifecycle outcome"})
					failed = true
				}
				if answer.Source != nil && answer.Source.Stale {
					c.Diag.Warnf("line %d: lifecycle source data is stale", lineNo)
				}
			}
		}
		if err := c.Out.Record(answer); err != nil {
			return c.Fail(errors.New("cannot write lifecycle answer"))
		}
		if c.Out.Broken() {
			return ExitOK
		}
	}
	if failed {
		return ExitFailed
	}
	if inputFailed {
		return ExitProblems
	}
	return ExitOK
}

// readLifecycleLine bounds each line independently and drains an oversized
// one, so later queries still get their outcomes.
func readLifecycleLine(r *bufio.Reader) ([]byte, bool, error) {
	var line []byte
	tooLong := false
	for {
		part, err := r.ReadSlice('\n')
		if !tooLong {
			if len(line)+len(part) > matchMaxInput+1 {
				tooLong = true
				line = nil
			} else {
				line = append(line, part...)
			}
		}
		switch err {
		case nil:
			line = bytes.TrimSuffix(line, []byte("\n"))
			return line, tooLong || len(line) > matchMaxInput, nil
		case bufio.ErrBufferFull:
			continue
		case io.EOF:
			if len(part) != 0 || len(line) != 0 || tooLong {
				return line, tooLong || len(line) > matchMaxInput, nil
			}
			return nil, false, io.EOF
		default:
			return nil, false, err
		}
	}
}

func structuredHardware(resp *api.LifecycleResponse) domain.LifecycleLookup {
	answer := domain.LifecycleLookup{
		Outcome: "not-found",
		Source:  &domain.LifecycleProvenance{Name: domain.LifecycleSourceName, URL: "https://eol.network", FetchedAt: resp.FetchedAt, Stale: resp.Stale},
	}
	if len(resp.Records) == 1 && resp.Records[0].Match == domain.LifecycleExact {
		answer.Outcome = "matched"
		answer.Match = map[string]string{"product": "exact-model"}
		answer.Hardware = &resp.Records[0]
		answer.Source.URL = resp.Records[0].Source.URL
	} else if len(resp.Records) > 0 {
		answer.Outcome = "ambiguous"
		for i := range resp.Records {
			answer.Candidates = append(answer.Candidates, domain.LifecycleCandidate{Hardware: &resp.Records[i]})
		}
	}
	return answer
}
