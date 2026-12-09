-- The database the compose pg_hba.conf signs in to by Kerberos alone, and the roles its pg_ident.conf maps
-- dbselect@DBSELECT.TEST to (kerberos_reader) and does not (kerberos_stranger).
SELECT 'CREATE DATABASE kerberos' WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'kerberos')
\gexec
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'kerberos_reader') THEN CREATE ROLE kerberos_reader LOGIN; END IF;
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'kerberos_stranger') THEN CREATE ROLE kerberos_stranger LOGIN; END IF;
END $$;
