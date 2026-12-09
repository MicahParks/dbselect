-- The test database and its logins, run by `just db` as dbselect_admin each time: every statement is skipped, or
-- sets what it set, once done.
CREATE DATABASE IF NOT EXISTS dbselect;
CREATE USER IF NOT EXISTS dbselect IDENTIFIED WITH sha256_password BY 'dbselect' DEFAULT DATABASE dbselect;
-- dbselect@DBSELECT.TEST signs in as dbselect by Kerberos over HTTP too, set each time: the server's users outlive
-- its container.
ALTER USER dbselect IDENTIFIED WITH sha256_password BY 'dbselect', kerberos REALM 'DBSELECT.TEST';
GRANT ALL ON dbselect.* TO dbselect;
CREATE USER IF NOT EXISTS dbselect_plain IDENTIFIED WITH sha256_password BY 'dbselect' DEFAULT DATABASE dbselect;
GRANT SELECT ON dbselect.* TO dbselect_plain;
-- The test login sees and stops every running query and lists every table's partitions, as an administrator's
-- would; the plain login reads the test database and nothing else.
GRANT SELECT ON system.processes TO dbselect;
GRANT SELECT ON system.parts TO dbselect;
