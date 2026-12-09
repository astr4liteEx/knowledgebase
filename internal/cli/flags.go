package cli

// Flags are the flags of one invocation, by long name.
type Flags struct {
	values map[string][]string
}

// Has reports whether the flag was given.
func (f *Flags) Has(name string) bool {
	_, ok := f.values[name]
	return ok
}

// String is the flag's value; the last one when it was given twice.
func (f *Flags) String(name string) string {
	vs := f.values[name]
	if len(vs) == 0 {
		return ""
	}
	return vs[len(vs)-1]
}

// Strings is every value of a repeatable flag, in order.
func (f *Flags) Strings(name string) []string { return append([]string(nil), f.values[name]...) }

// Bool is a switch's state.
func (f *Flags) Bool(name string) bool { return f.String(name) == "true" }
