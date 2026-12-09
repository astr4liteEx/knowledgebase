-- Local names for software lifecycle identifiers. This is reference data,
-- like lifecycle_dataset: it has no revisions and is never synced or
-- exported. A product alias resolves a scanner's product name to a canonical
-- endoflife.date product ID, and a CPE alias resolves a CPE key the source
-- does not list to one it does.
CREATE TABLE lifecycle_aliases (
    kind   TEXT NOT NULL CHECK (kind IN ('product', 'cpe')),
    alias  TEXT NOT NULL,
    target TEXT NOT NULL,
    PRIMARY KEY (kind, alias)
) STRICT;
