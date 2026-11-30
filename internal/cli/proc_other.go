//go:build !unix

package cli

import "os/exec"

func setProcessGroup(*exec.Cmd) {}
