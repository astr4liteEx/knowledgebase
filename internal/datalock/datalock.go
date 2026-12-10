// Package datalock is the data directory's single-writer lock. knowledgebase-server
// serve holds it for its whole life; offline writers take it before they
// touch the database. A second server on the same data directory, or an
// offline write beside a running server, is refused instead of interleaving
// writes (ADR 0006). It also serialises migrations.
//
// The lock is an advisory flock on <data>/knowledgebase.lock. The kernel releases it
// when the process exits, so a crash never leaves a stale lock; the PID in the
// file is only for the error message.
package datalock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// FileName is the lock file inside the data directory.
const FileName = "knowledgebase.lock"

// ErrLocked means another process holds the lock.
var ErrLocked = errors.New("data directory is in use")

// LockedError names the holder when it is known.
type LockedError struct {
	Dir string
	PID int
}

func (e *LockedError) Error() string {
	if e.PID > 0 {
		return fmt.Sprintf("data directory %s is in use by process %d (a running knowledgebase-server?)", e.Dir, e.PID)
	}
	return fmt.Sprintf("data directory %s is in use (a running knowledgebase-server?)", e.Dir)
}

func (e *LockedError) Unwrap() error { return ErrLocked }

// Lock is a held data directory lock.
type Lock struct {
	file *os.File
	path string
}

// Acquire takes the lock without waiting. It creates the data directory
// (0700) and the lock file (0600) when they are missing.
func Acquire(dir string) (*Lock, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("datalock: empty data directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("datalock: create data directory: %w", err)
	}
	path := filepath.Join(dir, FileName)
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("datalock: open %s: %w", path, err)
	}
	if err := tryLock(file); err != nil {
		pid := readPID(path)
		file.Close()
		if errors.Is(err, errWouldBlock) {
			return nil, &LockedError{Dir: dir, PID: pid}
		}
		return nil, fmt.Errorf("datalock: lock %s: %w", path, err)
	}
	if err := file.Truncate(0); err == nil {
		_, _ = file.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	}
	return &Lock{file: file, path: path}, nil
}

// Release drops the lock. It is safe to call more than once.
func (l *Lock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	_ = l.file.Truncate(0)
	err := unlock(l.file)
	if closeErr := l.file.Close(); err == nil {
		err = closeErr
	}
	l.file = nil
	return err
}

// Path returns the lock file path.
func (l *Lock) Path() string { return l.path }

func readPID(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0
	}
	return pid
}
