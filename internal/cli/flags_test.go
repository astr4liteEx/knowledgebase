package cli

import (
	"fmt"
	"strings"
)

// parseFlags is the old GNU-style parser, kept for tests that build a
// Context without a cobra invocation.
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
				return nil, nil, fmt.Errorf("unknown flag %s: long flags take two dashes", arg)
			}
		}
		f, ok := c.flag(name)
		if !ok {
			return nil, nil, fmt.Errorf("unknown flag %s", flagDisplay(arg))
		}
		if f.Value == "" {
			switch {
			case !hasValue:
				value = "true"
			case value == "true" || value == "false":
			default:
				return nil, nil, fmt.Errorf("--%s takes no value", f.Name)
			}
		} else if !hasValue {
			if i+1 >= len(args) {
				return nil, nil, fmt.Errorf("--%s needs a value %s", f.Name, f.Value)
			}
			i++
			value = args[i]
		}
		if !f.Repeat && f.Value != "" && flags.Has(f.Name) && flags.String(f.Name) != value {
			return nil, nil, fmt.Errorf("--%s is given twice", f.Name)
		}
		flags.values[f.Name] = append(flags.values[f.Name], value)
	}
	return positional, flags, nil
}

// flagDisplay names a flag in a message without its value.
func flagDisplay(arg string) string {
	if eq := strings.IndexByte(arg, '='); eq >= 0 {
		return arg[:eq]
	}
	return arg
}
