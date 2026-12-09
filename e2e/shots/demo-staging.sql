-- The demo's staging database (just shots): a copy of acme, made with it as the template, whose app schema is then
-- taken a release ahead of production, as Acme's staging server has it, for the schema compare. Five changes:
--   accounts: status_page_host dropped, since a status page has a table of its own, status_pages, which
--   production lacks.
--   monitors: a column added (timeout_ms), a default changed (interval_seconds), and an index added.
--   users: email's type changed to the longest address there is.
--   events: an index renamed.
-- A template copies no database's settings, so acme's are set again.
BEGIN;

ALTER DATABASE acme_staging SET search_path = app, billing;
ALTER DATABASE acme_staging SET timezone = 'UTC';
SET LOCAL search_path = app, billing;

CREATE TABLE app.status_pages (
    account_id bigint PRIMARY KEY REFERENCES app.accounts (id) ON DELETE CASCADE,
    host text NOT NULL UNIQUE,
    theme text NOT NULL DEFAULT 'light',
    published_at timestamptz
);
COMMENT ON TABLE app.status_pages IS 'An account''s public status page.';
INSERT INTO app.status_pages (account_id, host)
SELECT id, status_page_host FROM app.accounts WHERE status_page_host IS NOT NULL;
ALTER TABLE app.accounts DROP COLUMN status_page_host;

ALTER TABLE app.monitors
    ALTER COLUMN interval_seconds SET DEFAULT 30,
    ADD COLUMN timeout_ms integer NOT NULL DEFAULT 5000;
CREATE INDEX monitors_account_region_idx ON app.monitors (account_id, region);

ALTER TABLE app.users ALTER COLUMN email TYPE varchar(320);

ALTER INDEX app.events_name_idx RENAME TO events_name_occurred_at_idx;

COMMIT;
