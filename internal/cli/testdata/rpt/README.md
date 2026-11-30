# rpt schemas

`problem.schema.json` and `version.schema.json` are copied from
[`astr4liteEx/rpt`](https://github.com/astr4liteEx/rpt) at schema version 3 so
the `problem` and `version` records kb prints are validated in CI without
network access or an rpt installation. They are test data only; rpt owns the
kinds and their schemas. The copies are unmodified except for the surrounding
directory.

rpt's `command.schema.json` is not copied. Its `source` enum (`builtin`,
`plugin`) and `roles` enum (`checker`, `filter`, `writer`, `renderer`) do not
yet admit the `extension` source and the `source` and `sink` roles that
chainable-tools §5 defines and nessie already prints (nessie issue 07, decided
2026-11-23); kb follows nessie and the tests check its `command` records
against the members rpt's schema requires instead.
