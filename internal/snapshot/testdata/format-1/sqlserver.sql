CREATE SCHEMA {schema}

CREATE SEQUENCE {schema}.tickets AS int START WITH 20 INCREMENT BY 5 MINVALUE 10 MAXVALUE 9000 CYCLE CACHE 7

CREATE TABLE {schema}.parent (id int IDENTITY CONSTRAINT parent_pk PRIMARY KEY, code varchar(20) NOT NULL CONSTRAINT parent_code UNIQUE)

CREATE TABLE {schema}.everything (id bigint NOT NULL IDENTITY(5, 2), part smallint NOT NULL, [Unit Price] decimal(10,2) CONSTRAINT everything_price DEFAULT -1.50,
  note nvarchar(40) CONSTRAINT everything_note DEFAULT N'it''s \ one', body nvarchar(max), code varchar(20) COLLATE Latin1_General_BIN2, made datetime2(3) CONSTRAINT everything_made DEFAULT sysutcdatetime(),
  day date CONSTRAINT everything_first DEFAULT '2026-01-31', [key] uniqueidentifier CONSTRAINT everything_key DEFAULT newid(), cash money,
  ticket int CONSTRAINT everything_ticket DEFAULT (NEXT VALUE FOR {schema}.tickets), parent_id int, total AS (part * 2) PERSISTED,
  CONSTRAINT everything_pk PRIMARY KEY (id, part), CONSTRAINT everything_pair UNIQUE NONCLUSTERED (part, code),
  CONSTRAINT everything_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.parent (id) ON UPDATE CASCADE ON DELETE SET NULL,
  CONSTRAINT everything_kind CHECK (code IN ('a', 'b') OR (part > 0 AND day IS NOT NULL)))

CREATE UNIQUE INDEX everything_day ON {schema}.everything (day DESC) INCLUDE (note) WHERE part > 0

EXEC sys.sp_addextendedproperty @name = N'MS_Description', @value = N'one line, a tab	"quotes", a \ and é ✓', @level0type = N'SCHEMA', @level0name = N'{schema}', @level1type = N'TABLE', @level1name = N'everything'

EXEC sys.sp_addextendedproperty @name = N'MS_Description', @value = N'in <euros> & cents', @level0type = N'SCHEMA', @level0name = N'{schema}', @level1type = N'TABLE', @level1name = N'everything', @level2type = N'COLUMN', @level2name = N'Unit Price'

CREATE TRIGGER {schema}.everything_touch ON {schema}.everything AFTER INSERT, UPDATE AS
BEGIN
  SET NOCOUNT ON; -- a semicolon; and a quote '
END

CREATE TRIGGER {schema}.everything_off ON {schema}.everything AFTER DELETE AS SET NOCOUNT ON

DISABLE TRIGGER {schema}.everything_off ON {schema}.everything

CREATE TABLE {schema}.[odd ]] name.é] ([ a b] int, [SELECT] text)

CREATE VIEW {schema}.noted WITH SCHEMABINDING AS SELECT id, note FROM {schema}.everything WHERE note IS NOT NULL

CREATE FUNCTION {schema}.add_two(@a int, @b int = 2) RETURNS int AS BEGIN RETURN @a + @b END

CREATE PROCEDURE {schema}.nothing @a int AS SELECT @a AS a
