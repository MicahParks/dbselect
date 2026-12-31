import { describe, expect, it } from "vitest";

import { sqlDialect } from "./dialects";
import { joinAt, levelAt, starAt, type Source } from "./resolve";
import { statementAt, statementsOf, tokensOf, type Token } from "./tokens";

/** at is the statement around the cursor a text marks with ^, and where that is. */
function at(dialect: string, marked: string): { tokens: Token[]; pos: number } {
  const pos = marked.indexOf("^");
  const sql = marked.replace("^", "");
  const slice = (from: number, to: number) => sql.slice(from, to);
  const tokens = tokensOf(sqlDialect(dialect).language.parser.parse(sql), slice, 0, sql.length);
  return { tokens: statementAt(statementsOf(tokens, slice, sql.length), pos)?.tokens ?? [], pos };
}

/** shown is an entry in short: "schema.table handle", with ? for one that is no table. */
function shown(source: Source): string {
  const { table, handle, aliased } = source;
  const name = table
    ? [table.schema?.written, table.name.written].filter((n) => n !== undefined).join(".")
    : "?";
  return aliased || !table ? `${name} ${handle?.written ?? ""}`.trim() : name;
}

function tables(dialect: string, marked: string): string[] | "not sure" | "nowhere" {
  const { tokens, pos } = at(dialect, marked);
  const level = levelAt(tokens, pos);
  if (!level) {
    return "nowhere";
  }
  return level.sure ? level.sources.map(shown) : "not sure";
}

const EVERY = [
  "PostgreSQL",
  "MySQL",
  "MariaSQL",
  "SQLite",
  "MSSQL",
  "PLSQL",
  "Firebird",
  "ClickHouse",
  "Trino",
];

const shared: [string, string, string[] | "not sure" | "nowhere"][] = [
  ["one table", "SELECT ^ FROM orders", ["orders"]],
  ["an alias", "SELECT ^ FROM orders o", ["orders o"]],
  ["an alias with AS", "SELECT ^ FROM orders AS o WHERE o.id = 1", ["orders o"]],
  ["a schema", "SELECT ^ FROM sales.orders o", ["sales.orders o"]],
  ["quoted names", 'SELECT ^ FROM "Sales"."My Orders" "o 1"', ['"Sales"."My Orders" "o 1"']],
  ["a comma join", "SELECT ^ FROM orders o, customers c", ["orders o", "customers c"]],
  [
    "joins of each kind",
    "SELECT ^ FROM a JOIN b ON a.id = b.id LEFT JOIN c ON c.id = b.id RIGHT OUTER JOIN d x ON x.id = 1 CROSS JOIN e",
    ["a", "b", "c", "d x", "e"],
  ],
  ["USING", "SELECT ^ FROM a JOIN b USING (id) JOIN c ON c.id = b.id", ["a", "b", "c"]],
  ["a subquery", "SELECT ^ FROM a, (SELECT * FROM b) x JOIN c ON c.id = x.id", ["a", "? x", "c"]],
  ["within a subquery", "SELECT * FROM a, (SELECT ^ FROM b) x", ["b"]],
  ["within a subquery of a condition", "SELECT * FROM a WHERE id IN (SELECT ^ FROM b y)", ["b y"]],
  ["beside a subquery in the list", "SELECT (SELECT 1 FROM b), ^ FROM a", ["a"]],
  ["a function's parentheses", "SELECT count(^) FROM a", ["a"]],
  ["a CTE's own name", "WITH x AS (SELECT 1) SELECT ^ FROM x JOIN a ON a.id = x.id", ["? x", "a"]],
  ["within a CTE", "WITH x AS (SELECT ^ FROM a) SELECT * FROM x", ["a"]],
  [
    "a CTE seen from a later one",
    "WITH x AS (SELECT 1), y AS (SELECT ^ FROM x, b) SELECT 1",
    ["? x", "b"],
  ],
  ["a CTE with columns", "WITH x (id) AS (SELECT 1) SELECT ^ FROM x", ["? x"]],
  ["a CTE's name with a schema is a table", "WITH x AS (SELECT 1) SELECT ^ FROM s.x", ["s.x"]],
  ["the first of a union", "SELECT ^ FROM a UNION ALL SELECT * FROM b", ["a"]],
  ["the second of a union", "SELECT * FROM a UNION ALL SELECT ^ FROM b", ["b"]],
  ["the statement at the cursor", "SELECT * FROM a; SELECT ^ FROM b; SELECT * FROM c", ["b"]],
  ["no table yet", "SELECT ^", []],
  ["a FROM alone", "SELECT ^ FROM", []],
  ["a name half typed", "SELECT * FROM a JOIN b^", ["a", "b"]],
  ["a schema half typed", "SELECT ^ FROM a, b.", ["a", "?"]],
  ["a join half typed", "SELECT ^ FROM a JOIN", ["a"]],
  ["a condition half typed", "SELECT ^ FROM a JOIN b ON", ["a", "b"]],
  ["two names in a row", "SELECT ^ FROM a b c", "not sure"],
  ["a function", "SELECT ^ FROM f(1) x, a", ["? x", "a"]],
  ["three names", "SELECT ^ FROM one.two.three t", ["? t"]],
  ["columns named anew", "SELECT ^ FROM a AS x (one, two)", ["? x"]],
  ["comments", "SELECT ^ -- FROM b\nFROM /* c, */ a", ["a"]],
  ["a FROM in a call", "SELECT EXTRACT(YEAR FROM d), ^ FROM a", ["a"]],
  ["IS DISTINCT FROM", "SELECT a IS DISTINCT FROM b, ^ FROM c", ["c"]],
  ["the end of the list", "SELECT ^ FROM a WHERE b ORDER BY c", ["a"]],
  ["an unclosed parenthesis", "SELECT ^ FROM a WHERE id IN (SELECT id FROM b", ["a"]],
  ["an UPDATE", "UPDATE orders SET ^", ["orders"]],
  ["an UPDATE's subquery", "UPDATE orders SET a = (SELECT ^ FROM b)", ["b"]],
  ["a DELETE", "DELETE FROM orders WHERE ^", ["orders"]],
  ["an INSERT", "INSERT INTO orders (^) VALUES (1)", "not sure"],
  ["an INSERT's query", "INSERT INTO orders SELECT ^ FROM a", ["a"]],
  ["a definition", "CREATE TABLE a (^)", "nowhere"],
  ["a view's query", "CREATE VIEW v AS SELECT ^ FROM a", ["a"]],
];

const own: [string, string, string, string[] | "not sure" | "nowhere"][] = [
  ["PostgreSQL", "LATERAL", "SELECT ^ FROM a, LATERAL (SELECT * FROM b) x", ["a", "? x"]],
  ["PostgreSQL", "ONLY", "SELECT ^ FROM ONLY a x", ["a x"]],
  ["PostgreSQL", "a sample", "SELECT ^ FROM a TABLESAMPLE system (1) JOIN b ON true", ["a", "b"]],
  [
    "PostgreSQL",
    "UPDATE FROM",
    "UPDATE a SET b = ^ FROM c, d x WHERE a.id = c.id",
    ["a", "c", "d x"],
  ],
  ["PostgreSQL", "DELETE USING", "DELETE FROM a x USING b, c WHERE ^", ["a x", "b", "c"]],
  [
    "PostgreSQL",
    "MERGE",
    "MERGE INTO a x USING b ON x.id = b.id WHEN MATCHED THEN DELETE^",
    ["a x", "b"],
  ],
  ["PostgreSQL", "a lock", "SELECT ^ FROM a FOR UPDATE OF a", ["a"]],
  [
    "PostgreSQL",
    "a write in a CTE",
    "WITH x AS (DELETE FROM a WHERE ^ RETURNING *) SELECT * FROM x",
    ["a"],
  ],
  ["PostgreSQL", "DISTINCT ON", "SELECT DISTINCT ON (id) ^ FROM a", ["a"]],
  ["PostgreSQL", "a quote in a name", 'SELECT ^ FROM "a""b"', ['"a""b"']],
  [
    "PostgreSQL",
    "an upsert",
    "INSERT INTO a SELECT ^ FROM b ON CONFLICT (id) DO UPDATE SET c = 1",
    ["b"],
  ],
  ["PostgreSQL", "EXPLAIN", "EXPLAIN ANALYZE SELECT ^ FROM a", ["a"]],
  ["MySQL", "backticks", "SELECT ^ FROM `my db`.`or``ders` o", ["`my db`.`or``ders` o"]],
  ["MySQL", "an UPDATE of two", "UPDATE a x JOIN b ON x.id = b.id SET ^", ["a x", "b"]],
  ["MySQL", "a DELETE of two", "DELETE a, b FROM a JOIN b ON a.id = b.id WHERE ^", ["a", "b"]],
  ["MySQL", "a DELETE by its alias", "DELETE x FROM a x WHERE ^", ["a x"]],
  ["MySQL", "an index hint", "SELECT ^ FROM a USE INDEX (i) JOIN b ON 1", ["a", "b"]],
  ["MySQL", "a partition", "SELECT ^ FROM a PARTITION (p0) x", ["a x"]],
  ["MySQL", "STRAIGHT_JOIN", "SELECT ^ FROM a STRAIGHT_JOIN b ON 1", ["a", "b"]],
  ["MySQL", "a hash comment", "SELECT ^ # FROM b\nFROM a", ["a"]],
  ["MariaSQL", "LOW_PRIORITY", "UPDATE LOW_PRIORITY a SET ^", ["a"]],
  ["SQLite", "brackets", "SELECT ^ FROM [my orders] o", ["[my orders] o"]],
  ["SQLite", "UPDATE OR", "UPDATE OR IGNORE a SET ^", ["a"]],
  ["SQLite", "INDEXED BY", "SELECT ^ FROM a INDEXED BY i JOIN b", ["a", "b"]],
  ["MSSQL", "brackets", "SELECT ^ FROM [dbo].[My Orders] AS [o]", ["[dbo].[My Orders] [o]"]],
  ["MSSQL", "TOP", "SELECT TOP (10) ^ FROM a WITH (NOLOCK) JOIN b ON 1 = 1", ["a", "b"]],
  ["MSSQL", "a temporary table", "SELECT ^ FROM #work w", ["#work w"]],
  ["MSSQL", "APPLY", "SELECT ^ FROM a CROSS APPLY f(a.id) x", ["a", "? x"]],
  ["MSSQL", "UPDATE by its alias", "UPDATE x SET ^ FROM a x JOIN b ON x.id = b.id", ["a x", "b"]],
  ["MSSQL", "DELETE by its alias", "DELETE x FROM a AS x WHERE ^", ["a x"]],
  ["MSSQL", "DELETE FROM twice", "DELETE FROM x FROM a AS x WHERE ^", ["a x"]],
  ["MSSQL", "another database", "SELECT ^ FROM other.dbo.a", ["? a"]],
  ["MSSQL", "a batch", "SELECT * FROM a\nGO\nSELECT ^ FROM b\nGO\nSELECT * FROM c", ["b"]],
  [
    "MSSQL",
    "no semicolons",
    "SELECT * FROM a WHERE id = 1\nSELECT ^ FROM b\nSELECT * FROM c",
    ["b"],
  ],
  ["MSSQL", "PIVOT", "SELECT ^ FROM a PIVOT (sum(b) FOR c IN ([1])) p", "not sure"],
  ["PLSQL", "a link", "SELECT ^ FROM a@far", "not sure"],
  ["PLSQL", "MINUS", "SELECT * FROM a MINUS SELECT ^ FROM b", ["b"]],
  ["PLSQL", "a lone slash", "SELECT * FROM a\n/\nSELECT ^ FROM b", ["b"]],
  ["Firebird", "FIRST", "SELECT FIRST 10 ^ FROM a", ["a"]],
  ["ClickHouse", "FINAL", "SELECT ^ FROM db.a FINAL PREWHERE b", ["db.a"]],
  ["ClickHouse", "a table function", "SELECT ^ FROM numbers(10)", ["? numbers"]],
  ["ClickHouse", "ARRAY JOIN", "SELECT ^ FROM a ARRAY JOIN b", "not sure"],
  ["ClickHouse", "ANY LEFT JOIN", "SELECT ^ FROM a ANY LEFT JOIN b USING (id)", ["a", "b"]],
  ["Trino", "a catalog", "SELECT ^ FROM hive.web.a", ["? a"]],
  ["Trino", "UNNEST", "SELECT ^ FROM a CROSS JOIN UNNEST(b) AS t (c)", ["a", "? t"]],
  ["PartiQL", "a table", 'SELECT ^ FROM "Orders" WHERE id = 1', ['"Orders"']],
];

describe("levelAt", () => {
  for (const dialect of EVERY) {
    it.each(shared)(`%s (${dialect})`, (_, sql, want) => {
      const quoted = dialect === "MySQL" || dialect === "MariaSQL" ? sql.replaceAll('"', "`") : sql;
      const wanted =
        quoted === sql || typeof want === "string" ? want : want.map((w) => w.replaceAll('"', "`"));
      expect(tables(dialect, quoted)).toEqual(wanted);
    });
  }

  it.each(own)("%s: %s", (dialect, _, sql, want) => {
    expect(tables(dialect, sql)).toEqual(want);
  });
});

/** star is what a * before ^ stands for, its text with the tables; false is one that is not sure. */
function star(dialect: string, marked: string): string | false | undefined {
  const { tokens, pos } = at(dialect, marked);
  const found = starAt(tokens, pos);
  return (
    found?.sure &&
    `${marked.replace("^", "").slice(found.from, found.to)} of ${found.sources.map(shown).join(", ")}`
  );
}

describe("starAt", () => {
  it.each<[string, string, string, string | false | undefined]>([
    ["PostgreSQL", "alone", "SELECT *^ FROM a", "* of a"],
    ["PostgreSQL", "every table's", "SELECT *^ FROM a, b x", "* of a, b x"],
    ["PostgreSQL", "after a comma", "SELECT 1, *^ FROM a", "* of a"],
    ["PostgreSQL", "before a comma", "SELECT *^, 1 FROM a", "* of a"],
    [
      "PostgreSQL",
      "a table's",
      "SELECT o.*^, c.* FROM orders o JOIN customers c ON true",
      "o.* of orders o",
    ],
    ["PostgreSQL", "a schema's table's", "SELECT s.a.*^ FROM s.a, b", "s.a.* of s.a"],
    ["PostgreSQL", "a quoted table's", 'SELECT "A".*^ FROM "A"', '"A".* of "A"'],
    ["PostgreSQL", "in a subquery", "SELECT 1 WHERE EXISTS (SELECT *^ FROM a)", "* of a"],
    ["PostgreSQL", "after DISTINCT ON", "SELECT DISTINCT ON (id) *^ FROM a", "* of a"],
    ["PostgreSQL", "a table beside a subquery", "SELECT a.*^ FROM a, (SELECT 1) x", "a.* of a"],
    ["PostgreSQL", "a subquery's", "SELECT x.*^ FROM a, (SELECT 1) x", false],
    ["PostgreSQL", "all, one a subquery", "SELECT *^ FROM a, (SELECT 1) x", false],
    ["PostgreSQL", "a CTE's", "WITH x AS (SELECT 1) SELECT *^ FROM x", false],
    ["PostgreSQL", "one column of two", "SELECT *^ FROM a JOIN b USING (id)", false],
    ["PostgreSQL", "NATURAL", "SELECT *^ FROM a NATURAL JOIN b", false],
    ["PostgreSQL", "one table's under USING", "SELECT a.*^ FROM a JOIN b USING (id)", "a.* of a"],
    ["PostgreSQL", "a count", "SELECT COUNT(*^) FROM a", undefined],
    ["PostgreSQL", "a product", "SELECT b *^ FROM a", undefined],
    ["PostgreSQL", "a product of a call", "SELECT f(b) *^, c FROM a", undefined],
    ["PostgreSQL", "a product to come", "SELECT 2 *^ c FROM a", undefined],
    ["PostgreSQL", "in the WHERE", "SELECT 1 FROM a WHERE b = 2 *^", undefined],
    ["PostgreSQL", "in a comment", "SELECT 1 /* *^ */ FROM a", undefined],
    ["PostgreSQL", "in a string", "SELECT '*^' FROM a", undefined],
    ["PostgreSQL", "no FROM", "SELECT *^", undefined],
    ["PostgreSQL", "another's name", "SELECT z.*^ FROM a", false],
    ["PostgreSQL", "an alias hides the name", "SELECT s.a.*^ FROM s.a x", false],
    ["PostgreSQL", "a name twice", "SELECT a.*^ FROM a, s.a", false],
    ["PostgreSQL", "RETURNING", "DELETE FROM a WHERE b RETURNING *^", undefined],
    ["PostgreSQL", "a query of the insert", "INSERT INTO a SELECT *^ FROM b", "* of b"],
    ["MSSQL", "after TOP", "SELECT TOP 10 *^ FROM a", "* of a"],
    ["MSSQL", "after TOP in parentheses", "SELECT TOP (10) PERCENT *^ FROM [a b]", "* of [a b]"],
    ["MSSQL", "INTO", "SELECT *^ INTO #b FROM a", "* of a"],
    ["Firebird", "after FIRST", "SELECT FIRST 10 *^ FROM a", "* of a"],
    ["ClickHouse", "EXCEPT its own", "SELECT *^ EXCEPT (id) FROM a", undefined],
    ["ClickHouse", "beside a semi join", "SELECT *^ FROM a LEFT SEMI JOIN b ON a.id = b.id", false],
    ["Trino", "a table's", "SELECT a.*^ FROM a", "a.* of a"],
  ])("%s: %s", (dialect, _, sql, want) => {
    expect(star(dialect, sql)).toEqual(want);
  });
});

/** joining is a place for a join in short: what stands before it, and after ON what is joined. */
function joining(dialect: string, marked: string): string | undefined {
  const { tokens, pos } = at(dialect, marked);
  const found = joinAt(tokens, pos);
  if (!found) {
    return undefined;
  }
  const typed = marked.slice(found.from, pos);
  return [
    found.before.map(shown).join(", "),
    found.on ? `on ${shown(found.joined!)}` : "join",
    ...(typed ? [`"${typed}"`] : []),
  ].join(" ");
}

describe("joinAt", () => {
  it.each<[string, string, string | undefined]>([
    ["after JOIN", "SELECT * FROM a JOIN ^", "a join"],
    ["a name begun", "SELECT * FROM a x LEFT JOIN cu^", 'a x join "cu"'],
    ["after ON", "SELECT * FROM a JOIN b x ON ^", "a on b x"],
    ["a condition begun", "SELECT * FROM a JOIN b ON b^", 'a on b "b"'],
    ["the third", "SELECT * FROM a JOIN b ON a.id = b.id JOIN ^", "a, b join"],
    ["before a WHERE", "SELECT * FROM a JOIN ^ WHERE a.id = 1", "a join"],
    ["before another join", "SELECT * FROM a JOIN ^ JOIN b ON 1 = 1", "a join"],
    ["before a condition", "SELECT * FROM a JOIN b ON ^ b.id = 1", undefined],
    ["a name with its dot", "SELECT * FROM a JOIN b ON b.^", undefined],
    ["a name with its alias to come", "SELECT * FROM a JOIN b ^", undefined],
    ["CROSS JOIN", "SELECT * FROM a CROSS JOIN ^", undefined],
    ["NATURAL JOIN", "SELECT * FROM a NATURAL JOIN ^", undefined],
    ["in a comment", "SELECT * FROM a JOIN b -- ON ^", undefined],
    ["in a subquery", "SELECT * FROM z WHERE id IN (SELECT 1 FROM a JOIN ^)", "a join"],
    ["in a condition's parentheses", "SELECT * FROM a JOIN b ON (^", undefined],
    ["an UPDATE's", "UPDATE a SET b = 1 FROM c JOIN ^", "a, c join"],
    ["FROM", "SELECT * FROM ^", undefined],
  ])("%s", (_, sql, want) => {
    expect(joining("PostgreSQL", sql)).toEqual(want);
  });
});
