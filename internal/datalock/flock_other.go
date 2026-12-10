//go:build !unix

package datalock

import (
	"errors"
	"os"
)

// knowledgebase-server ships for Linux only. Elsewhere the lock is a no-op so the code
// still builds for development; it does not protect the data directory.
var errWouldBlock = errors.New("would block")

func tryLock(*os.File) error { return nil }

func unlock(*os.File) error { return nil }
