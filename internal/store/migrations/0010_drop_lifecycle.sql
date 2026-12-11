-- Lifecycle facts belong to the source platform, not the knowledge base.
-- These were cache/reference tables with no revisions and no content: losing
-- them only means asking the source platform again. Stored entries, types,
-- keys, changes and audit rows are untouched. Old auth/admin tables stay
-- dormant (K3). This migration drops lifecycle tables only.
DROP TABLE IF EXISTS lifecycle_answers;
DROP TABLE IF EXISTS lifecycle_dataset;
DROP TABLE IF EXISTS lifecycle_aliases;
