CREATE TABLE only_here (id INT PRIMARY KEY, hidden INT INVISIBLE DEFAULT 7, made BINARY(16) DEFAULT (UUID_TO_BIN(UUID())), located POINT SRID 4326, note TEXT, KEY note_expression ((LOWER(LEFT(note, 10)))));
INSERT INTO only_here (id, hidden, located, note) VALUES (1, 8, ST_GeomFromText('POINT(45 90)', 4326), 'a'), (2, NULL, NULL, NULL);
