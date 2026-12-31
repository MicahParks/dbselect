SET NAMES utf8mb4;
SET SESSION sql_mode = 'NO_ENGINE_SUBSTITUTION', time_zone = '+00:00';

CREATE TABLE everything (
    id INT PRIMARY KEY,
    tiny TINYINT, yes TINYINT(1), small SMALLINT, medium MEDIUMINT, whole INT, big BIGINT, big_unsigned BIGINT UNSIGNED, padded INT(8) UNSIGNED ZEROFILL,
    exact DECIMAL(65,30), money DECIMAL(12,2), whole_exact DECIMAL(40,0), single FLOAT, twice DOUBLE,
    one_bit BIT(1), bits BIT(10), many_bits BIT(64),
    day DATE, at TIME, at_micro TIME(6), stamp DATETIME, stamp_micro DATETIME(6), zoned TIMESTAMP NULL, zoned_micro TIMESTAMP(6) NULL, in_year YEAR,
    fixed CHAR(5), varied VARCHAR(30), tiny_text TINYTEXT, some_text TEXT, medium_text MEDIUMTEXT, long_text LONGTEXT,
    fixed_bytes BINARY(6), varied_bytes VARBINARY(30), tiny_blob TINYBLOB, some_blob BLOB, medium_blob MEDIUMBLOB, long_blob LONGBLOB,
    mood ENUM('glad', 'it''s fine', 'so, so', 'back\\slash', ''), several SET('a', 'b c', 'd''e'),
    doc JSON,
    latin VARCHAR(30) CHARACTER SET latin1, wide VARCHAR(30) CHARACTER SET utf16, plain VARCHAR(30) CHARACTER SET ascii COLLATE ascii_bin, by_bytes VARCHAR(30) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin,
    any_shape GEOMETRY, spot POINT, piece LINESTRING, area POLYGON, spots MULTIPOINT, pieces MULTILINESTRING, areas MULTIPOLYGON, shapes GEOMETRYCOLLECTION
) DEFAULT CHARSET = utf8mb4;
INSERT INTO everything (id) VALUES (1);
INSERT INTO everything VALUES (
    2, 127, 1, 32767, 8388607, 2147483647, 9223372036854775807, 18446744073709551615, 42,
    12345678901234567890123456789012345.123456789012345678901234567890, 1.50, 1234567890123456789012345678901234567890, 3.40282e38, 1.7976931348623157e308,
    b'1', b'1010101010', b'1111111111111111111111111111111111111111111111111111111111111111',
    '2026-01-31', '838:59:59', '15:04:05.123456', '2026-01-31 15:04:05', '2026-01-31 15:04:05.123456', '2026-01-31 15:04:05', '2038-01-19 03:14:07.999999', 2026,
    'ab', 'varied', 'tiny', 'some', 'medium', 'long',
    x'000102ff', x'00270d0a5c1a22ff', x'00', x'89504e470d0a1a0a', x'5c30', x'27292c28',
    'it''s fine', 'a,d''e', '{"a": [1, 2.50, null], "b": "é \\"q\\" \\\\ \\n"}',
    'Zoë', 'Zoë 東京', 'plain', '🚲 é',
    ST_GeomFromText('POINT(1.5 -2)'), ST_GeomFromText('POINT(0 0)'), ST_GeomFromText('LINESTRING(0 0, 1 1)'), ST_GeomFromText('POLYGON((0 0, 0 1, 1 1, 0 0))'), ST_GeomFromText('MULTIPOINT(0 0, 1 1)'), ST_GeomFromText('MULTILINESTRING((0 0, 1 1), (2 2, 3 3))'), ST_GeomFromText('MULTIPOLYGON(((0 0, 0 1, 1 1, 0 0)))'), ST_GeomFromText('GEOMETRYCOLLECTION(POINT(1 1), LINESTRING(0 0, 1 1))')
);
INSERT INTO everything (id, tiny, yes, small, medium, whole, big, big_unsigned, padded, exact, money, whole_exact, single, twice, one_bit, bits, many_bits, day, at, at_micro, stamp, zoned, in_year, fixed, varied, some_text, fixed_bytes, varied_bytes, some_blob, mood, several, doc)
    VALUES (3, -128, 0, -32768, -8388608, -2147483648, -9223372036854775808, 0, 0, -0.000000000000000000000000000001, -0.01, -1, -1.17549e-38, 2.2250738585072014e-308, b'0', 0, 0, '0000-00-00', '-838:59:59', '-00:00:00.000001', '0000-00-00 00:00:00', '1970-01-01 00:00:01', 0, '', '', '', '', '', '', '', '', '""'),
           (4, 0, 2, 0, 0, 0, 0, 1, 4294967295, 0, 0, 0, 0.1, 0.1, NULL, 1, 1, '1000-01-01', '00:00:00', '24:00:00', '9999-12-31 23:59:59', NULL, 1901, 'NULL', 'NULL', 'NULL', 'NULL', 'NULL', 'NULL', NULL, NULL, 'null'),
           (5, 1, NULL, 1, 1, 1, 1, 1, 1, 1.1, 1.1, 1, 1e10, 1e22, NULL, NULL, 256, '2026-02-00', '12:00:00', '12:00:00.1', '2026-01-01 00:00:00', NULL, 2155, 'a b', '\\N', '\\.', NULL, NULL, NULL, 'back\\slash', 'a,b c,d''e', '[]');

CREATE TABLE texts (id INT PRIMARY KEY, name TEXT NOT NULL, value LONGTEXT COMMENT 'it''s; "text"\nin two lines') DEFAULT CHARSET = utf8mb4 COMMENT = 'text that looks like SQL; CREATE TABLE x (y int); -- it''s';
INSERT INTO texts VALUES
    (1, 'null', NULL), (2, 'empty', ''), (3, 'null word', 'NULL'), (4, 'copy null', '\\N'), (5, 'end', '\\.'), (6, 'end in lines', 'before\n\\.\nafter'),
    (8, 'tab', 'a\tb\t'), (9, 'breaks', '\r\n\n\r'), (10, 'slashes', '\\ \\\\ \\t \\n \\'''), (11, 'controls', '\0\Z\b\x01\x7f'), (12, 'rows', '),('), (13, 'statement', '''); DROP TABLE x; --'),
    (14, 'complete', '-- Dump completed on 2026-01-01  0:00:00'), (15, 'complete line', '\n\n-- Dump completed on 2026-01-01  0:00:00\n'), (17, 'quotes', '''"`'), (18, 'comment', '/* never closed'), (19, 'unicode', 'Zürich 東京 🚲 é'),
    (20, 'spaces', '   '), (21, 'client', '\n\\! touch /tmp/never\nsource x;\ndelimiter ;;\n'), (22, 'insert', '\nINSERT INTO `texts` VALUES (99,\'no\',\'no\');\n'), (23, 'long', REPEAT('a long value; ', 30000)), (24, 'semicolons', ';;;'),
    (26, 'double', 'it''''s'), (27, 'trailing', 'ends with \\'), (28, 'percent', '%s %d \\n'), (29, 'conditional', '*/ /*!40000 SELECT 1 */;'), (30, 'hash', '# not a comment\n-- nor this');

CREATE TABLE bytes (id INT PRIMARY KEY, value LONGBLOB);
INSERT INTO bytes SELECT a.i * 16 + b.i, UNHEX(CONCAT(HEX(a.i), HEX(b.i)))
    FROM (SELECT 0 i UNION SELECT 1 UNION SELECT 2 UNION SELECT 3 UNION SELECT 4 UNION SELECT 5 UNION SELECT 6 UNION SELECT 7 UNION SELECT 8 UNION SELECT 9 UNION SELECT 10 UNION SELECT 11 UNION SELECT 12 UNION SELECT 13 UNION SELECT 14 UNION SELECT 15) a,
         (SELECT 0 i UNION SELECT 1 UNION SELECT 2 UNION SELECT 3 UNION SELECT 4 UNION SELECT 5 UNION SELECT 6 UNION SELECT 7 UNION SELECT 8 UNION SELECT 9 UNION SELECT 10 UNION SELECT 11 UNION SELECT 12 UNION SELECT 13 UNION SELECT 14 UNION SELECT 15) b;
SET SESSION group_concat_max_len = 100000;
INSERT INTO bytes SELECT 256, UNHEX(GROUP_CONCAT(HEX(value) ORDER BY id SEPARATOR '')) FROM bytes WHERE id < 256;
INSERT INTO bytes VALUES (257, ''), (258, NULL), (259, '0x41'), (260, 'text, as it happens');

CREATE TABLE Orders (id INT PRIMARY KEY, Total DECIMAL(10,2));
CREATE TABLE customers (id INT PRIMARY KEY, name VARCHAR(50) NOT NULL UNIQUE);
CREATE TABLE orders (id INT PRIMARY KEY AUTO_INCREMENT, customer_id INT NOT NULL, total DECIMAL(10,2), note TEXT, KEY note_start (note(10)), CONSTRAINT orders_customer FOREIGN KEY (customer_id) REFERENCES customers (id) ON DELETE CASCADE);
INSERT INTO Orders VALUES (1, 10.00), (2, 9.00), (3, 100.50);
INSERT INTO customers VALUES (1, 'Ann'), (2, 'Zoë'), (3, 'O''Brien');
INSERT INTO orders VALUES (1, 1, 1.50, 'first'), (2, 1, 20.00, NULL), (3, 3, 9.10, '');

CREATE TABLE `it's a "table"; (odd), ``東京``` (
    `select` INT PRIMARY KEY, `a.b` TEXT, `with "quotes" and 'more'` TEXT, `UPPER` TEXT, `Zürich` TEXT, `a ``tick``` TEXT, `ends, (with) -- comment` TEXT, `back\slash` TEXT, `PRIMARY KEY` TEXT DEFAULT NULL
);
INSERT INTO `it's a "table"; (odd), ``東京``` VALUES (1, 'dot', 'quotes', 'upper', 'umlaut', 'tick', 'comment', 'slash', 'key'), (2, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL);

CREATE TABLE made (price DECIMAL(10,2), id INT PRIMARY KEY, total DECIMAL(12,2) GENERATED ALWAYS AS (price * quantity) STORED, quantity INT, label VARCHAR(50) GENERATED ALWAYS AS (CONCAT('no; ', quantity)) VIRTUAL, note TEXT);
INSERT INTO made (price, id, quantity, note) VALUES (1.50, 1, 2, 'x'), (NULL, 2, NULL, NULL), (0.10, 3, 3, '');

CREATE TABLE measures (day DATE NOT NULL, sensor INT NOT NULL, value DOUBLE, PRIMARY KEY (day, sensor))
    PARTITION BY RANGE (YEAR(day)) (PARTITION p2025 VALUES LESS THAN (2026), PARTITION p2026 VALUES LESS THAN (2027), PARTITION rest VALUES LESS THAN MAXVALUE);
INSERT INTO measures SELECT DATE_ADD('2024-12-01', INTERVAL id DAY), id % 3, id / 10 FROM bytes WHERE id < 256;

CREATE TABLE `empty` (id INT PRIMARY KEY, value TEXT);

CREATE TABLE many (id BIGINT PRIMARY KEY, customer VARCHAR(40), amount DECIMAL(14,4), at DATETIME, note TEXT, raw VARBINARY(8));
INSERT INTO many SELECT i, CONCAT('customer ', i % 997), (i * 37 % 100003) / 7, DATE_ADD('2026-01-01', INTERVAL i MINUTE), CASE i % 5 WHEN 0 THEN NULL WHEN 1 THEN '' WHEN 2 THEN CONCAT('it''s, (', i, '),\nline') ELSE CONCAT('note ', i) END, UNHEX(LPAD(HEX(i), 8, '0'))
    FROM (SELECT a.id * 256 + b.id + 1 AS i FROM bytes a, bytes b WHERE a.id < 160 AND b.id < 256) n WHERE i <= 40000 ORDER BY i;

CREATE VIEW big_orders AS SELECT o.id, c.name, o.total FROM orders o JOIN customers c ON c.id = o.customer_id WHERE o.total > 5 AND c.name <> 'a;b';
CREATE VIEW a_first_view AS SELECT * FROM big_orders;

DELIMITER ;;
CREATE TRIGGER orders_touch BEFORE UPDATE ON orders FOR EACH ROW BEGIN
    -- A comment; with a quote '
    IF NEW.note = 'x;y' THEN SET NEW.note = 'two; statements'; END IF;
END;;
CREATE FUNCTION next_one(a INT) RETURNS INT DETERMINISTIC COMMENT 'the next; one' BEGIN
    DECLARE b INT DEFAULT 1; /* ; */
    RETURN a + b;
END;;
CREATE PROCEDURE tidy(IN n INT, OUT done TEXT) BEGIN
    DELETE FROM `empty` WHERE id = n;
    SET done = ';';
END;;
CREATE EVENT nightly ON SCHEDULE EVERY 1 DAY STARTS '2036-01-01' DISABLE DO BEGIN DELETE FROM `empty`; SET @a = ';'; END;;
DELIMITER ;
