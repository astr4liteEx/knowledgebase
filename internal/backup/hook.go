package backup

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// HookTimeout is how long the post-backup command may run.
const HookTimeout = 10 * time.Minute

// hookOutputLimit caps the captured output; the rest is dropped and marked.
const hookOutputLimit = 64 * 1024

// HookResult is what the post-backup command did.
type HookResult struct {
	Status   string
	Output   string
	Error    string
	Duration time.Duration
}

// RunHook runs the post-backup command with /bin/sh: the backup's path is $1,
// the working directory is the backup directory, and the environment is the
// server's without KNOWLEDGEBASE_* variables, so the first-run admin token never reaches
// it. The process group is killed at the timeout. Its output is captured,
// capped and returned for the log; a failure never deletes the backup.
func RunHook(ctx context.Context, command, path string, timeout time.Duration) HookResult {
	if timeout <= 0 {
		timeout = HookTimeout
	}
	start := time.Now()
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", command, "kb-backup-hook", path)
	cmd.Dir = filepath.Dir(path)
	cmd.Env = hookEnvironment()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second
	out := &limitedBuffer{max: hookOutputLimit}
	cmd.Stdout = out
	cmd.Stderr = out
	err := cmd.Run()
	result := HookResult{Output: out.String(), Duration: time.Since(start)}
	switch {
	case runCtx.Err() == context.DeadlineExceeded:
		result.Status = "failed"
		result.Error = fmt.Sprintf("post-backup command timed out after %s", timeout)
	case err != nil:
		result.Status = "failed"
		result.Error = "post-backup command failed: " + err.Error()
	default:
		result.Status = "ok"
	}
	return result
}

func hookEnvironment() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "KNOWLEDGEBASE_") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

// limitedBuffer keeps the first max bytes written to it.
type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := b.max - b.buf.Len()
	if room <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > room {
		b.buf.Write(p[:room])
		b.truncated = true
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.buf.String()
	if b.truncated {
		s += "\n[output truncated]"
	}
	return s
}
