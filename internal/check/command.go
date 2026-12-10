package check

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func (r *Runner) runCommand(ctx context.Context, run domain.CheckRun, def Definition, change *domain.Change, snapshot *domain.MapWorld, staged *stagedChange) domain.CheckRun {
	command := stringConfig(def.Config, "command")
	if command == "" {
		run.Status = domain.CheckFailed
		run.Error = "command check has no command"
		return run
	}
	dir, err := os.MkdirTemp(r.tempRoot(), "kb-check-*")
	if err != nil {
		run.Status = domain.CheckFailed
		run.Error = err.Error()
		return run
	}
	defer os.RemoveAll(dir)
	if err := staged.write(dir); err != nil {
		run.Status = domain.CheckFailed
		run.Error = err.Error()
		return run
	}
	args := append([]string{}, listConfig(def.Config, "args")...)
	format := stringConfig(def.Config, "format")
	switch format {
	case "", "none":
	case "markdown", "text", "records":
		args = append(args, staged.files(format)...)
	default:
		run.Status = domain.CheckFailed
		run.Error = fmt.Sprintf("unknown check format %q", format)
		return run
	}
	timeout := r.timeoutFor(ctx, def)
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(execCtx, command, args...)
	cmd.Dir = dir
	cmd.Env = r.environment(def, dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second
	stdout := &capBuffer{max: r.maxOutput()}
	stderr := &capBuffer{max: r.maxOutput()}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = cmd.Run()
	run.Stdout = stdout.String()
	run.Stderr = stderr.String()
	if cmd.ProcessState != nil {
		code := cmd.ProcessState.ExitCode()
		run.ExitCode = &code
	}
	if execCtx.Err() == context.DeadlineExceeded {
		run.Status = domain.CheckFailed
		run.Error = fmt.Sprintf("check timed out after %s", timeout)
		return run
	}
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code := exitErr.ExitCode()
			run.ExitCode = &code
			if code != 0 && code != 1 {
				run.Status = domain.CheckFailed
				run.Error = fmt.Sprintf("checker exited %d", code)
				return run
			}
		} else {
			run.Status = domain.CheckFailed
			run.Error = err.Error()
			return run
		}
	}
	problems := r.parseProblems(stdout.buf.String(), def, staged)
	run.Problems = problems
	run.Status = statusFromProblems(problems)
	if err != nil && run.Status != domain.CheckFailed {
		run.Status = domain.CheckFailed
		run.Error = "checker exited 1 without an error problem"
	}
	return run
}

func (r *Runner) parseProblems(output string, def Definition, staged *stagedChange) domain.Problems {
	entryIDs := make(map[string]bool, len(staged.Entries))
	for _, entry := range staged.Entries {
		entryIDs[entry.Entry.ID] = true
	}
	var problems domain.Problems
	seen := make(map[string]bool)
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var problem domain.Problem
		if err := json.Unmarshal([]byte(line), &problem); err != nil {
			continue
		}
		if problem.Kind != domain.KindProblem {
			continue
		}
		if problem.Path == "" {
			problem.Path = "-"
		}
		if problem.XKBEntry == "" {
			base := filepath.Base(problem.Path)
			for _, ext := range []string{".json", ".md", ".txt"} {
				base = strings.TrimSuffix(base, ext)
			}
			if entryIDs[base] {
				problem.XKBEntry = base
			}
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

func (r *Runner) environment(def Definition, dir string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"TMPDIR=" + dir,
		"LANG=C.UTF-8",
		"LC_ALL=C.UTF-8",
		"NO_COLOR=1",
		"TERM=dumb",
		"KNOWLEDGEBASE_CHECK=1",
	}
	if values, ok := def.Config["env"].(map[string]any); ok {
		for key, value := range values {
			if s, ok := value.(string); ok {
				env = append(env, key+"="+s)
			}
		}
	}
	for _, key := range listConfig(def.Config, "env_from") {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func (r *Runner) tempRoot() string {
	if r.TempRoot != "" {
		return r.TempRoot
	}
	return os.TempDir()
}
