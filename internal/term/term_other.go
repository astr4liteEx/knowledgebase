//go:build !unix

package term

// The CLIs ship for Linux; elsewhere nothing is a terminal, so output is
// always JSON Lines.
func isTerminal(uintptr) bool { return false }

func width(uintptr) int { return 0 }
