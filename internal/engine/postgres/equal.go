package postgres

// The page writes "name" = 'Ada' to find the rows of a value someone points at, and runs it, so that = may not be
// another login's. It writes OPERATOR(pg_catalog.=) where it could be, which fewer can read, and so nowhere else.

// equalWith begins the query of a relation's columns with the ColumnDetails.equal_schema of each of their types.
//
// others are the types that an = of the database's own takes on its left. within is every type within one of those or of
// a column's: itself and a domain's base at the same depth, and an array's elements a depth further, as PostgreSQL takes
// an array for another whose elements it takes for the other's.
//
// An = of another schema than a type's own may be taken for that where its left side takes any type, or this one: as it
// is, or cast without a word. One of a type that PostgreSQL does not have itself loses there to the built-in = for text,
// a number, and the like, which has the type it prefers, so that an extension whose type text is cast to changes nothing
// for a column of text.
//
// The = of an extension's type is not found at all where the session's path leaves its schema out. One that names
// pg_catalog late finds another = of two texts first, which the page compares a type without an = as, and may find another
// type by the name of one that the page casts to: text, or an oid's own.
const equalWith = `
WITH RECURSIVE columned AS MATERIALIZED (
  SELECT DISTINCT a.atttypid AS type FROM pg_catalog.pg_attribute a WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
), others AS MATERIALIZED (
  SELECT DISTINCT o.oprnamespace AS schema, o.oprleft AS type FROM pg_catalog.pg_operator o
  WHERE o.oprname = '=' AND o.oprkind = 'b' AND o.oprnamespace <> 'pg_catalog'::regnamespace
), within (type, id, depth) AS (
  SELECT x.type, x.type, 0 FROM (SELECT type FROM columned UNION SELECT type FROM others) x
  UNION
  SELECT w.type, CASE t.typtype WHEN 'd' THEN t.typbasetype ELSE t.typelem END, w.depth + CASE t.typtype WHEN 'd' THEN 0 ELSE 1 END
  FROM within w JOIN pg_catalog.pg_type t ON t.oid = w.id WHERE t.typtype = 'd' OR t.typcategory = 'A' AND t.typelem <> 0
), based AS MATERIALIZED (
  SELECT c.type, t.oid, t.typname, t.typcategory, ` + operatorsSQL + ` AS schema
  FROM columned c JOIN within w ON w.type = c.type AND w.depth = 0 JOIN pg_catalog.pg_type t ON t.oid = w.id AND t.typtype <> 'd'
), equals AS MATERIALIZED (
  SELECT b.type, CASE b.schema WHEN '' THEN 'pg_catalog' ELSE b.schema END AS schema FROM based b
  WHERE b.schema <> '' AND b.schema <> ALL (pg_catalog.current_schemas(false))
  OR EXISTS (
    SELECT FROM others o JOIN pg_catalog.pg_type l ON l.oid = o.type
    WHERE o.schema <> COALESCE((SELECT n.oid FROM pg_catalog.pg_namespace n WHERE n.nspname = b.schema), 0) AND (l.typtype = 'p' OR EXISTS (
      SELECT FROM within c JOIN within w ON w.depth = c.depth
      WHERE c.type = b.type AND w.type = o.type AND (w.id = c.id OR (w.id < 16384 OR b.oid >= 16384 OR b.typcategory IN ('A', 'R'))
        AND EXISTS (SELECT FROM pg_catalog.pg_cast x WHERE x.castsource = c.id AND x.casttarget = w.id AND x.castcontext = 'i')))))
  OR EXISTS (SELECT FROM pg_catalog.pg_operator o WHERE o.oprname = '=' AND o.oprleft = 'pg_catalog.text'::regtype AND o.oprright = 'pg_catalog.text'::regtype
             AND o.oprnamespace <> 'pg_catalog'::regnamespace)
  OR pg_catalog.to_regtype('text') <> 'pg_catalog.text'::regtype OR b.oid < 16384 AND b.typname ~ '^reg' AND pg_catalog.to_regtype(b.typname::text) <> b.oid
)`

const equalSQL = `COALESCE((SELECT e.schema FROM equals e WHERE e.type = a.atttypid), '')`
