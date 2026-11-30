//go:build unix

package term

import (
	"errors"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// ReadPassword asks for a secret on the terminal f: it turns echo off, then
// writes prompt to out, reads one line and ends the prompt's line, and puts
// the terminal back as it was, afterwards and also when an interrupt ends
// the process during the prompt. Echo goes off before the prompt shows, so
// nothing typed after it is shown. The line ending is not part of the
// result.
func ReadPassword(f *os.File, out io.Writer, prompt string) (string, error) {
	fd := int(f.Fd())
	old, err := unix.IoctlGetTermios(fd, ioctlReadTermios)
	if err != nil {
		return "", errors.New("not a terminal")
	}
	quiet := *old
	quiet.Lflag &^= unix.ECHO
	quiet.Lflag |= unix.ICANON | unix.ISIG
	quiet.Iflag |= unix.ICRNL
	if err := unix.IoctlSetTermios(fd, ioctlWriteTermios, &quiet); err != nil {
		return "", err
	}
	restore := func() { _ = unix.IoctlSetTermios(fd, ioctlWriteTermios, old) }
	signals := make(chan os.Signal, 1)
	done := make(chan struct{})
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		select {
		case sig := <-signals:
			restore()
			// Die of the signal as the process would have without the
			// prompt.
			signal.Reset(sig)
			if s, ok := sig.(syscall.Signal); ok {
				_ = syscall.Kill(os.Getpid(), s)
			}
		case <-done:
		}
	}()
	defer func() {
		signal.Stop(signals)
		close(done)
		restore()
	}()
	_, _ = io.WriteString(out, prompt)
	line, err := readLine(f)
	_, _ = io.WriteString(out, "\n")
	return line, err
}

// readLine reads up to a newline, a byte at a time so nothing after the
// line is consumed.
func readLine(r io.Reader) (string, error) {
	var b strings.Builder
	buf := make([]byte, 1)
	for {
		n, err := r.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				return strings.TrimSuffix(b.String(), "\r"), nil
			}
			b.WriteByte(buf[0])
			if b.Len() > 64<<10 {
				return "", errors.New("the line is too long")
			}
		}
		if errors.Is(err, io.EOF) {
			if b.Len() == 0 {
				return "", io.EOF
			}
			return b.String(), nil
		}
		if err != nil {
			return "", err
		}
	}
}
