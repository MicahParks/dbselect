-- One of the demo's regional databases (just shots): a copy of acme, made with it as the template, which keeps the
-- accounts of its own region, as Acme's deployments in the Americas, Europe, and Asia-Pacific hold them. The scenes
-- that need several databases, or one with something to put right, open these.
--   Every region has the indexes a migration tool left behind it: two repeat another's columns, and two foreign keys
--   have lost theirs.
--   Asia-Pacific is a release behind: its monitors cannot be paused yet.
-- A template copies no database's settings, so acme's are set again.
BEGIN;

DO $$ BEGIN
    EXECUTE format('ALTER DATABASE %I SET search_path = app, billing', current_database());
    EXECUTE format('ALTER DATABASE %I SET timezone = ''UTC''', current_database());
END $$;
SET LOCAL search_path = app, billing;

CREATE TEMP TABLE elsewhere ON COMMIT DROP AS
SELECT id FROM app.accounts
WHERE CASE WHEN country IN ('US', 'CA', 'MX', 'BR') THEN 'acme_us'
           WHEN country IN ('JP', 'AU', 'IN', 'SG') THEN 'acme_ap'
           ELSE 'acme_eu' END <> current_database();
DELETE FROM app.check_rollups WHERE monitor_id IN (SELECT id FROM app.monitors WHERE account_id IN (SELECT id FROM elsewhere));
DELETE FROM billing.invoices WHERE account_id IN (SELECT id FROM elsewhere);
DELETE FROM billing.subscriptions WHERE account_id IN (SELECT id FROM elsewhere);
DELETE FROM app.accounts WHERE id IN (SELECT id FROM elsewhere);
REFRESH MATERIALIZED VIEW app.region_daily;
REFRESH MATERIALIZED VIEW billing.mrr_monthly;

CREATE INDEX index_events_on_account_id ON app.events (account_id);
CREATE INDEX index_incidents_on_monitor_id ON app.incidents (monitor_id, started_at DESC);
DROP INDEX app.events_user_idx, billing.invoices_subscription_idx;

DO $$ BEGIN
    IF current_database() = 'acme_ap' THEN
        ALTER TABLE app.monitors DROP COLUMN paused;
    END IF;
END $$;

COMMIT;
