-- Firebird's other login, run by `just db` as SYSDBA each time: dbselect_plain, which holds nothing and sees its
-- own attachments alone.
CREATE OR ALTER USER dbselect_plain PASSWORD 'dbselect' USING PLUGIN Srp;
