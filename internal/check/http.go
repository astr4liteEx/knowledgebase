package check

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func (r *Runner) runHTTP(ctx context.Context, run domain.CheckRun, def Definition, change *domain.Change, staged *stagedChange) domain.CheckRun {
	rawURL := stringConfig(def.Config, "url")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(staged.Manifest))
	if err != nil {
		run.Status = domain.CheckFailed
		run.Error = err.Error()
		return run
	}
	req.Header.Set("Content-Type", "application/json")
	if headers, ok := def.Config["headers"].(map[string]any); ok {
		for key, value := range headers {
			if s, ok := value.(string); ok {
				req.Header.Set(key, s)
			}
		}
	}
	for _, key := range listConfig(def.Config, "headers_from") {
		if value, ok := os.LookupEnv(key); ok {
			req.Header.Set(key, value)
		}
	}
	client := &http.Client{
		Timeout: r.timeoutFor(ctx, def),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		run.Status = domain.CheckFailed
		run.Error = err.Error()
		return run
	}
	defer resp.Body.Close()
	body := &capBuffer{max: r.maxOutput()}
	_, _ = io.Copy(body, io.LimitReader(resp.Body, int64(r.maxOutput())+1))
	run.Stdout = body.String()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		run.Status = domain.CheckFailed
		run.Error = fmt.Sprintf("http check returned %s", resp.Status)
		return run
	}
	if strings.TrimSpace(body.buf.String()) == "" {
		run.Status = domain.CheckPassed
		return run
	}
	var response struct {
		Problems []domain.Problem `json:"problems"`
	}
	dec := json.NewDecoder(strings.NewReader(body.buf.String()))
	if err := dec.Decode(&response); err != nil {
		run.Status = domain.CheckFailed
		run.Error = "http check response is not JSON: " + err.Error()
		return run
	}
	run.Problems = r.normalizeProblems(response.Problems, def, staged)
	run.Status = statusFromProblems(run.Problems)
	return run
}

func (r *Runner) normalizeProblems(input []domain.Problem, def Definition, staged *stagedChange) domain.Problems {
	entryIDs := make(map[string]bool, len(staged.Entries))
	for _, entry := range staged.Entries {
		entryIDs[entry.Entry.ID] = true
	}
	var problems domain.Problems
	seen := make(map[string]bool)
	for _, problem := range input {
		if problem.Kind == "" {
			problem.Kind = domain.KindProblem
		}
		if problem.Kind != domain.KindProblem {
			continue
		}
		if problem.Path == "" {
			problem.Path = "-"
		}
		if problem.XKBEntry == "" && entryIDs[problem.Path] {
			problem.XKBEntry = problem.Path
		}
		if problem.Command == "" {
			problem.Command = def.Name
		}
		key := fmt.Sprintf("%s|%s|%d|%d|%s", problem.Rule, problem.Path, problem.Line, problem.Column, problem.Message)
		if seen[key] {
			continue
		}
		seen[key] = true
		problems = append(problems, problem)
		if len(problems) >= r.maxProblems() {
			limit := domain.NewWarning("limit", "check produced more than %d problems", r.maxProblems())
			limit.Command = def.Name
			problems = append(problems, limit)
			break
		}
	}
	return problems
}
