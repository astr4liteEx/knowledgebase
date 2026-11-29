# 02 — The documented configuration example has keys the server refuses

Type: design
Status: todo
Found in: 08

`.design/13-operations.md` shows `limits.check_output` and
`limits.render_output` in the example `config.yaml`, but `LimitsConfig` only
has `request_body`, so loading that example fails with an unknown key. Step 08
shows those limits read-only (fixed in v1) on the settings page. Either drop
the two keys from the example or accept them as fixed values; decide with
step 13's packaging, which ships an example configuration.

## Comments
