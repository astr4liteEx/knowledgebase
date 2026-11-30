package cli

import (
	"io"
)

func completionCommand() *Command {
	return &Command{
		Name:    "completion",
		Summary: "Print a shell completion script for kb",
		Usage:   "completion bash|zsh|fish",
		Output:  "<text>",
		Roles:   []string{"source"},
		Args:    CompleteShell,
		Notes: "Prints a completion script that calls kb __complete on each tab; it completes commands, flags, " +
			"types, keys, tags, entries, change IDs, formats and emits from the cache, and file names where a " +
			"command takes them. Load it in the shell: eval \"$(kb completion bash)\" in ~/.bashrc, " +
			"eval \"$(kb completion zsh)\" after compinit, or kb completion fish | source. The script needs kb on " +
			"PATH and asks the local cache, never the server.",
		Run: runCompletion,
	}
}

func runCompletion(c *Context) int {
	if len(c.Args) != 1 {
		return c.Usage("name one shell: bash, zsh or fish")
	}
	var script string
	switch c.Args[0] {
	case "bash":
		script = bashCompletion
	case "zsh":
		script = zshCompletion
	case "fish":
		script = fishCompletion
	default:
		return c.Usage("no completion for %s; try bash, zsh or fish", Clean(c.Args[0]))
	}
	if _, err := io.WriteString(c.Env.Stdout, script); err != nil && !isBrokenPipe(err) {
		return c.Fail(err)
	}
	return ExitOK
}

// bashCompletion is the bash script. It passes the words after kb and the word
// being completed to kb __complete, keeps the candidates before the directive
// line and lets bash complete files when the directive says so.
const bashCompletion = `# bash completion for kb. Load with: eval "$(kb completion bash)"
_kb_complete() {
	local line directive
	local -a lines items
	mapfile -t lines < <(kb __complete "${COMP_WORDS[@]:1:COMP_CWORD}" 2>/dev/null)
	directive="${lines[${#lines[@]}-1]#:}"
	unset 'lines[${#lines[@]}-1]'
	for line in "${lines[@]}"; do
		items+=("${line%%$'\t'*}")
	done
	if [ "$directive" = "4" ]; then
		COMPREPLY=($(compgen -W "${items[*]}" -- "${COMP_WORDS[COMP_CWORD]}"))
	else
		COMPREPLY=($(compgen -f -- "${COMP_WORDS[COMP_CWORD]}"))
	fi
}
complete -o default -F _kb_complete kb
`

// zshCompletion is the zsh script, written as a normal zsh completion
// function; compinit must be loaded before it.
const zshCompletion = `#compdef kb
# zsh completion for kb. Load with: eval "$(kb completion zsh)" after compinit.
_kb() {
	local line directive
	local -a args lines items
	args=("${words[2,$CURRENT]}")
	lines=("${(@f)$(kb __complete "${args[@]}" 2>/dev/null)}")
	directive="${lines[${#lines[@]}]#:}"
	lines=("${lines[1,${#lines[@]}-1]}")
	for line in "${lines[@]}"; do
		items+=("${line%%$'\t'*}")
	done
	if [ "$directive" = "4" ]; then
		compadd -a items
	else
		_files
	fi
}
compdef _kb kb
`

// fishCompletion is the fish script. A command with no -f keeps fish's file
// completion for the directive that asks for files.
const fishCompletion = `# fish completion for kb. Load with: kb completion fish | source
function __kb_complete
	set -l args (commandline -opc)
	set -l current (commandline -ct)
	set -l lines (kb __complete $args[2..-1] $current 2>/dev/null)
	set -l directive (string sub -s 2 -- $lines[-1])
	for line in $lines[1..-2]
		echo (string split -m 1 \t -- $line)[1]
	end
end
complete -c kb -a '(__kb_complete)'
`
