# 12 — The slim container smoke can fail on a log that has the line

Type: bug
Status: done
Found in: 13

`scripts/container-smoke.sh --slim` checked the startup warning with
`docker compose logs knowledgebase | grep -q "policy checks are disabled"` under
`set -o pipefail`. `grep -q` exits at the first match. If `docker compose
logs` still had lines to write, it died of SIGPIPE (status 141), pipefail
made the pipeline fail, and the script reported "the slim image did not log
that checks are disabled" for a log that held the line. The `container-slim`
CI job failed this way on the push of `ea168be` after passing on `d851c3b`:
whether `grep` exits before `docker` has written its last line is timing.

## Comments

- Fixed between steps 13 and 14 because it made CI on `main` fail: the
  script now reads the whole log into a variable and searches that, and says
  so if the log cannot be read. With a stub `docker` that pauses after the
  matching line, the old check failed 10 runs out of 10 and the new one
  passed 10 out of 10; it still fails when the line is missing.
- The other pipelines in `scripts/` that stop reading early are safe: their
  writer is `knowledgebase`, which catches SIGPIPE and exits 0, or writes all of its
  output in one write (`knowledgebase version`, `knowledgebase-server version`,
  `knowledgebase-server backup now`, `sed` on `.env`).
