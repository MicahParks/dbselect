-- CockroachDB's test logins, run by just db as root: dbselect owns the dbselect database and sees and cancels every
-- session's statements, dbselect_admin is an admin, and dbselect_plain holds nothing.
SET CLUSTER SETTING diagnostics.reporting.enabled = false;
CREATE DATABASE IF NOT EXISTS dbselect;
CREATE USER IF NOT EXISTS dbselect;
ALTER DATABASE dbselect OWNER TO dbselect;
GRANT SYSTEM VIEWACTIVITY, CANCELQUERY TO dbselect;
CREATE USER IF NOT EXISTS dbselect_admin;
GRANT admin TO dbselect_admin;
CREATE USER IF NOT EXISTS dbselect_plain;
GRANT CONNECT ON DATABASE dbselect TO dbselect_plain;
