-- The demo's staging database (just shots): a copy of acme, made with it as the template, whose app schema is then
-- taken a release ahead of production, as Acme's staging server has it, for the schema compare. Five changes:
--   accounts: status_page_host dropped, since a status page has a table of its own, status_pages, which
--   production lacks.
--   monitors: a column added (timeout_ms), a default changed (interval_seconds), and an index added.
--   users: email's type changed to the longest address there is.
--   events: an index renamed.
-- For the data compare, its rows are the next release's too: a plan more and two changed (billing.plans), a region
-- more (app.regions), and four API keys fewer, which production has had made since the copy.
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

UPDATE billing.plans SET price_cents = 10900, monitor_limit = 150 WHERE code = 'team';
UPDATE billing.plans SET seats_included = 25 WHERE code = 'business';
INSERT INTO billing.plans (code, name, price_cents, "interval", monitor_limit, seats_included, extra_seat_cents)
VALUES ('scale', 'Scale', 59900, 'month', 2000, 40, 1250);
INSERT INTO app.regions VALUES ('sa-east', 'São Paulo', 'South America');
DELETE FROM app.api_keys WHERE id IN (SELECT id FROM app.api_keys ORDER BY created_at DESC, id DESC LIMIT 4);

COMMIT;
