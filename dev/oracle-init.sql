-- The test logins, made by `just db` as SYS in the root, each time: a login is made once, and a grant again
-- is no change. The image's APP_USER made dbselect in FREEPDB1 with DB_DEVELOPER_ROLE.
WHENEVER SQLERROR EXIT FAILURE
SET FEEDBACK OFF
-- A common user sees the pluggable databases from the root, its container data being all of them.
DECLARE
  n NUMBER;
BEGIN
  SELECT COUNT(*) INTO n FROM dba_users WHERE username = 'C##DBSELECT';
  IF n = 0 THEN
    EXECUTE IMMEDIATE 'CREATE USER c##dbselect IDENTIFIED BY dbselect CONTAINER = ALL';
  END IF;
END;
/
GRANT CREATE SESSION, SELECT_CATALOG_ROLE TO c##dbselect CONTAINER = ALL;
ALTER USER c##dbselect SET CONTAINER_DATA = ALL CONTAINER = CURRENT;
ALTER SESSION SET CONTAINER = FREEPDB1;
-- The test login reads every session and a statement's plan statistics, as an administrator's would, and may not
-- end a session; dbselect_plain sees only its own; dbselect_admin may end and cancel any.
DECLARE
  PROCEDURE make(login VARCHAR2) IS
    n NUMBER;
  BEGIN
    SELECT COUNT(*) INTO n FROM dba_users WHERE username = UPPER(login);
    IF n = 0 THEN
      EXECUTE IMMEDIATE 'CREATE USER ' || login || ' IDENTIFIED BY dbselect';
    END IF;
  END;
BEGIN
  make('dbselect_plain');
  make('dbselect_admin');
END;
/
-- dbselect_kerberos is the principal dbselect@DBSELECT.TEST, which the compose KDC's ticket signs in as.
DECLARE
  n NUMBER;
BEGIN
  SELECT COUNT(*) INTO n FROM dba_users WHERE username = 'DBSELECT_KERBEROS';
  IF n = 0 THEN
    EXECUTE IMMEDIATE 'CREATE USER dbselect_kerberos IDENTIFIED EXTERNALLY AS ''dbselect@DBSELECT.TEST''';
  END IF;
END;
/
GRANT SELECT_CATALOG_ROLE TO dbselect;
GRANT CREATE SESSION TO dbselect_plain, dbselect_kerberos;
GRANT CREATE SESSION, ALTER SYSTEM, SELECT_CATALOG_ROLE TO dbselect_admin;
EXIT
