# rpt schemas

`problem.schema.json` and `version.schema.json` are rpt's records kb emits and
reads. `finding.schema.json` and `scope.schema.json` are copied from
[`astr4liteEx/rpt`](https://github.com/astr4liteEx/rpt) at schema version 3 so
the seeded emit and the match pipeline are validated in CI without network
access or an rpt installation. They are test data only; rpt owns the kinds and
their schemas. The copies are unmodified except for the surrounding
directory.
