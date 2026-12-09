-- The secure node's passwords, run by just db as root after dev/cockroachdb-init.sql: each test login signs in by
-- the password dbselect, which an insecure node refuses to set.
ALTER USER dbselect WITH PASSWORD 'dbselect';
ALTER USER dbselect_admin WITH PASSWORD 'dbselect';
ALTER USER dbselect_plain WITH PASSWORD 'dbselect';
