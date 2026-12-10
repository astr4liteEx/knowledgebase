# 08 — Nothing hooks knowledgebase __complete up to a shell

Type: task
Status: done
Found in: 09

Step 09 built `knowledgebase __complete` (cobra's protocol, as report and nessie answer
it), and steps 10 and 11 fill in its data candidates. `.design/10-cli.md`
says it implements bash, zsh and fish completion, but no step gives users
the shell side: the script that calls `knowledgebase __complete` on each tab. report has
`report completion bash|zsh|fish|powershell` (cobra's generators); nessie has
none.

Decide in step 13 (packaging and docs): either a `knowledgebase completion <shell>`
command that prints the script (a new command in `.design/10-cli.md`, built
from the command table like the rest), or scripts shipped in the release
archive and copied by `install.sh`. Document the setup in the README either
way.

## Comments

## Resolution

Step 13 added `knowledgebase completion bash|zsh|fish`. Each script calls `knowledgebase
__complete` and is covered by a syntax check and the command table tests.
The README shows `eval "$(knowledgebase completion bash)"`, the zsh `compinit` form and
`knowledgebase completion fish | source`; `install.sh` installs the binary and
`knowledgebase-stats`, and leaves shell profiles to the user.

