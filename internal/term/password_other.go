//go:build !unix

package term

import (
	"errors"
	"io"
	"os"
)

// ReadPassword needs a Unix terminal; kb ships for Linux.
func ReadPassword(*os.File, io.Writer, string) (string, error) {
	return "", errors.New("not a terminal")
}
