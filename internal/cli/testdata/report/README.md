# report schemas

`problem.schema.json` and `version.schema.json` are chainkit's shared records
knowledgebase emits and reads. `finding.schema.json` and `scope.schema.json` are copied from
[`astr4liteEx/report`](https://github.com/astr4liteEx/report) at schema version 3 so
the seeded emit and the match pipeline are validated in CI without network
access or an report installation. They are test data only; report owns the kinds and
their schemas. The copies are unmodified except for the surrounding
directory.
