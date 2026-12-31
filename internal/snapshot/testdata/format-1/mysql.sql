CREATE DATABASE {schema} CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci

CREATE TABLE {schema}.parent (id int PRIMARY KEY AUTO_INCREMENT, code varchar(20) NOT NULL UNIQUE)

CREATE TABLE {schema}.everything (id bigint unsigned NOT NULL AUTO_INCREMENT, part tinyint NOT NULL, `Unit Price` decimal(10,2) DEFAULT -1.50 COMMENT 'in <euros> & cents',
  note varchar(40) DEFAULT 'it''s \\ "one"', body text, state enum('new','it''s "done"','1') NOT NULL DEFAULT 'new', tags set('a','b'), data json,
  made timestamp NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, fixed char(3), day date DEFAULT '2026-01-31', parent_id int,
  amount int DEFAULT (1 + 2), total int GENERATED ALWAYS AS (part * 2) STORED, hidden int INVISIBLE,
  PRIMARY KEY (id, part), CONSTRAINT everything_pair UNIQUE (part, fixed), UNIQUE INDEX everything_day (day),
  INDEX everything_body (body(20)), INDEX everything_lower ((lower(note))), FULLTEXT INDEX everything_words (note),
  CONSTRAINT everything_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.parent (id) ON UPDATE CASCADE ON DELETE SET NULL,
  CONSTRAINT everything_kind CHECK (fixed IN ('a', 'b') OR (part > 0 AND day IS NOT NULL)))
  AUTO_INCREMENT = 77 COMMENT = 'one line\nand another\r\n\twith a tab, "quotes", a \\ and é ✓'

CREATE TRIGGER {schema}.everything_touch BEFORE INSERT ON {schema}.everything FOR EACH ROW BEGIN
  SET NEW.note = COALESCE(NEW.note, ''); -- a semicolon; and a quote '
END

CREATE TABLE {schema}.`odd `` name.é` (`a b` int, `SELECT` text)

CREATE TABLE {schema}.days (id int, day date NOT NULL) PARTITION BY RANGE (YEAR(day)) (PARTITION p2026 VALUES LESS THAN (2027), PARTITION later VALUES LESS THAN MAXVALUE)

CREATE SQL SECURITY INVOKER VIEW {schema}.noted AS SELECT id, note FROM {schema}.everything WHERE note IS NOT NULL WITH CASCADED CHECK OPTION

CREATE FUNCTION {schema}.add_two(a int, b int) RETURNS int DETERMINISTIC RETURN a + b

CREATE PROCEDURE {schema}.nothing(IN a int, OUT b int) SET b = a
