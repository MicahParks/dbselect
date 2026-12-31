CREATE TABLE parent (id INTEGER PRIMARY KEY AUTOINCREMENT, code TEXT NOT NULL UNIQUE)

CREATE TABLE everything (id INTEGER NOT NULL, part int, "Unit Price" DECIMAL(10,2) DEFAULT -1.50, note TEXT DEFAULT 'it''s \ one', any_value,
  code VARCHAR(20) COLLATE NOCASE, made TEXT DEFAULT CURRENT_TIMESTAMP, day TEXT DEFAULT (date('now')), parent_id INTEGER,
  total INTEGER GENERATED ALWAYS AS (part * 2) STORED,
  CONSTRAINT everything_pk PRIMARY KEY (id, part), CONSTRAINT everything_pair UNIQUE (part, code),
  CONSTRAINT everything_parent_fk FOREIGN KEY (parent_id) REFERENCES parent (id) ON UPDATE CASCADE ON DELETE SET NULL,
  -- a comment; with a quote '
  CONSTRAINT everything_kind CHECK (code IN ('a', 'b') OR (part > 0 AND day IS NOT NULL)))

CREATE UNIQUE INDEX everything_day ON everything (day) WHERE part > 0

CREATE INDEX everything_lower ON everything (lower(note))

CREATE TRIGGER everything_touch AFTER UPDATE ON everything BEGIN
  UPDATE everything SET note = 'u' WHERE id = NEW.id AND note = '';
END

CREATE TABLE "odd "" name.é" (" a b" integer, "SELECT" text)

CREATE TABLE pairs (a INTEGER, b INTEGER, PRIMARY KEY (a, b)) WITHOUT ROWID

CREATE TABLE exact (a INTEGER, b TEXT) STRICT

CREATE VIEW noted AS SELECT id, note
FROM everything WHERE note IS NOT NULL
