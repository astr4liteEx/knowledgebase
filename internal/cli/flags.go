package cli

import (
	"fmt"
	"strings"
)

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

// UsageError is a wrong flag or argument: exit 2.
type UsageError struct{ Message string }

func (e *UsageError) Error() string { return e.Message }

func usagef(format string, args ...any) error {
	return &UsageError{Message: fmt.Sprintf(format, args...)}
}

// parseFlags reads GNU-style flags (cli-tools §2): --flag, --flag value and
// --flag=value, anywhere among the arguments unless the command takes flags
// first. -- ends the flags; - is an argument. The only short flag is -h.
func parseFlags(c *Command, args []string) ([]string, *Flags, error) {
	flags := &Flags{values: map[string][]string{}}
	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return append(positional, args[i+1:]...), flags, nil
		case arg == "-" || !strings.HasPrefix(arg, "-"):
			positional = append(positional, arg)
			if c.FlagsFirst {
				return append(positional, args[i+1:]...), flags, nil
			}
			continue
		}
		var name, value string
		hasValue := false
		if strings.HasPrefix(arg, "--") {
			name = arg[2:]
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				name, value, hasValue = name[:eq], name[eq+1:], true
			}
		} else {
			name = arg[1:]
			if len(name) != 1 {
				return nil, nil, usagef("unknown flag %s: long flags take two dashes", arg)
			}
		}
		f, ok := c.flag(name)
		if !ok {
			return nil, nil, usagef("unknown flag %s", flagDisplay(arg))
		}
		if f.Value == "" {
			switch {
			case !hasValue:
				value = "true"
			case value == "true" || value == "false":
			default:
				return nil, nil, usagef("--%s takes no value", f.Name)
			}
		} else if !hasValue {
			if i+1 >= len(args) {
				return nil, nil, usagef("--%s needs a value %s", f.Name, f.Value)
			}
			i++
			value = args[i]
		}
		if !f.Repeat && f.Value != "" && flags.Has(f.Name) && flags.String(f.Name) != value {
			return nil, nil, usagef("--%s is given twice", f.Name)
		}
		flags.values[f.Name] = append(flags.values[f.Name], value)
	}
	return positional, flags, nil
}

// flagDisplay names a flag in a message without its value, which might be
// a secret typed in the wrong place.
func flagDisplay(arg string) string {
	if eq := strings.IndexByte(arg, '='); eq >= 0 {
		return arg[:eq]
	}
	return arg
}
