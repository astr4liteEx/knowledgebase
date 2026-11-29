package seed

// CheckSeedYAML returns the embedded check definitions and sets. The check
// package parses and validates it; seed deliberately does not import store or
// check, so store tests can import seed without a cycle.
func CheckSeedYAML() ([]byte, error) {
	return files.ReadFile("checks.yaml")
}
