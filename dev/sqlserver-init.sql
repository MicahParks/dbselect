-- The test database and its login, which owns that database and nothing on the server. Run by `just db` as
-- sa, each time: every statement is skipped once done.
IF DB_ID('dbselect') IS NULL CREATE DATABASE dbselect;
GO
-- A read sees the last committed rows instead of waiting for a transaction that holds them, as on the other
-- engines.
IF NOT EXISTS (SELECT 1 FROM sys.databases WHERE name = 'dbselect' AND is_read_committed_snapshot_on = 1)
    ALTER DATABASE dbselect SET READ_COMMITTED_SNAPSHOT ON WITH ROLLBACK IMMEDIATE;
GO
IF SUSER_ID('dbselect') IS NULL
    CREATE LOGIN dbselect WITH PASSWORD = 'Dbselect-1', CHECK_POLICY = OFF, DEFAULT_DATABASE = dbselect;
GO
USE dbselect;
IF USER_ID('dbselect') IS NULL CREATE USER dbselect FOR LOGIN dbselect;
-- Made a member again, it would wait for a transaction that made a schema, and IS_ROLEMEMBER for one that made a user.
IF NOT EXISTS (SELECT 1 FROM sys.database_role_members WHERE role_principal_id = USER_ID('db_owner') AND member_principal_id = USER_ID('dbselect'))
    ALTER ROLE db_owner ADD MEMBER dbselect;
GO
-- The test login sees every session's state, as an administrator's would; the plain login sees only its own.
-- VIEW SERVER PERFORMANCE STATE is 2022's, VIEW SERVER STATE before: each is named in a string, since 2019
-- refuses the batch that names the newer one.
USE master;
DECLARE @view NVARCHAR(40) = IIF(CAST(SERVERPROPERTY('ProductMajorVersion') AS INT) >= 16,
                                 N'VIEW SERVER PERFORMANCE STATE', N'VIEW SERVER STATE');
IF NOT EXISTS (SELECT 1 FROM sys.server_permissions p JOIN sys.server_principals l ON l.principal_id = p.grantee_principal_id
               WHERE l.name = 'dbselect' AND p.permission_name = @view)
    EXEC (N'GRANT ' + @view + N' TO dbselect');
IF SUSER_ID('dbselect_plain') IS NULL
    CREATE LOGIN dbselect_plain WITH PASSWORD = 'Dbselect-1', CHECK_POLICY = OFF, DEFAULT_DATABASE = dbselect;
GO
USE dbselect;
IF USER_ID('dbselect_plain') IS NULL CREATE USER dbselect_plain FOR LOGIN dbselect_plain;
GO
