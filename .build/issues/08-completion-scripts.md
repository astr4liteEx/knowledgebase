# 08 — Nothing hooks kb __complete up to a shell

Type: task
Status: todo
Found in: 09

Step 09 built `kb __complete` (cobra's protocol, as rpt and nessie answer
it), and steps 10 and 11 fill in its data candidates. `.design/10-cli.md`
says it implements bash, zsh and fish completion, but no step gives users
the shell side: the script that calls `kb __complete` on each tab. rpt has
`rpt completion bash|zsh|fish|powershell` (cobra's generators); nessie has
none.

Decide in step 13 (packaging and docs): either a `kb completion <shell>`
command that prints the script (a new command in `.design/10-cli.md`, built
from the command table like the rest), or scripts shipped in the release
archive and copied by `install.sh`. Document the setup in the README either
way.

## Comments
