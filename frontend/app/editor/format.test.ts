import { describe, expect, it } from "vitest";

import { canFormat, formatSql } from "./format";

describe("formatSql", () => {
  const cases: Record<string, { dialect: string; sql: string; want: string }> = {
    "upper-cases keywords and leaves names, functions, and types as typed": {
      dialect: "postgresql",
      sql: `select id, "Name", now()::date, count(*) from "e2e".customers c where active = true and name ilike 'a%' limit 3`,
      want: [
        "SELECT",
        "  id,",
        '  "Name",',
        "  now()::date,",
        "  count(*)",
        "FROM",
        '  "e2e".customers c',
        "WHERE",
        "  active = TRUE",
        "  AND name ILIKE 'a%'",
        "LIMIT",
        "  3",
      ].join("\n"),
    },
    "keeps a dollar-quoted body and a comment whole, and parts statements": {
      dialect: "postgresql",
      sql: "select $tag$it's   not;  sql$tag$; -- done\nselect 1",
      want: ["SELECT", "  $tag$it's   not;  sql$tag$;", "", "-- done", "SELECT", "  1"].join("\n"),
    },
    "reads MySQL's backticks and its null-safe equal": {
      dialect: "mysql",
      sql: "select `na``me` from `t` where x <=> null limit 5, 10",
      want: [
        "SELECT",
        "  `na``me`",
        "FROM",
        "  `t`",
        "WHERE",
        "  x <=> NULL",
        "LIMIT",
        "  5, 10",
      ].join("\n"),
    },
    "reads MariaDB's RETURNING": {
      dialect: "mariadb",
      sql: "insert into t (a) values (1) returning id",
      want: ["INSERT INTO", "  t (a)", "VALUES", "  (1)", "RETURNING", "  id"].join("\n"),
    },
    "reads SQLite's bracket names and numbered parameters": {
      dialect: "sqlite",
      sql: "select [b] from t where rowid = ?1",
      want: ["SELECT", "  [b]", "FROM", "  t", "WHERE", "  rowid = ?1"].join("\n"),
    },
    "reads T-SQL's brackets, Unicode strings, and parameters": {
      dialect: "transactsql",
      sql: "select top (5) [na]]me], N'it''s' from [dbo].[t] where x = @p1",
      want: [
        "SELECT",
        "  TOP (5) [na]]me],",
        "  N'it''s'",
        "FROM",
        "  [dbo].[t]",
        "WHERE",
        "  x = @p1",
      ].join("\n"),
    },
    "keeps GO on a line of its own, where the splitter ends a batch": {
      dialect: "transactsql",
      sql: "select 1\ngo\nselect 2",
      want: ["SELECT", "  1", "GO", "SELECT", "  2"].join("\n"),
    },
    "reads PL/SQL's q-quotes and binds": {
      dialect: "plsql",
      sql: "select q'[it's; ok]', n from \"T\" where x = :1",
      want: ["SELECT", "  q'[it's; ok]',", "  n", "FROM", '  "T"', "WHERE", "  x = :1"].join("\n"),
    },
    "keeps a lone slash on a line of its own, where the splitter ends a statement": {
      dialect: "plsql",
      sql: "select 1 from dual\n/\nbegin\n  null;\nend;\n/\n",
      want: ["SELECT", "  1", "FROM", "  dual", "/", "BEGIN NULL;", "", "END;", "/", ""].join("\n"),
    },
    "reads Trino's strings, which take no backslash escape, and its clauses": {
      dialect: "trino",
      sql: "select \"a\", approx_distinct(b) from hive.sales.t where x = 'it''s\\' and y = ? group by 1 offset 5 limit 2",
      want: [
        "SELECT",
        '  "a",',
        "  approx_distinct(b)",
        "FROM",
        "  hive.sales.t",
        "WHERE",
        "  x = 'it''s\\'",
        "  AND y = ?",
        "GROUP BY",
        "  1",
        "OFFSET",
        "  5",
        "LIMIT",
        "  2",
      ].join("\n"),
    },
    "reads ClickHouse's backslash escapes, heredocs, and clauses": {
      dialect: "clickhouse",
      sql: "select `a`, count() from t final where x = 'it\\'s;' and y = $$z;$$ group by 1 settings max_threads = 2",
      want: [
        "SELECT",
        "  `a`,",
        "  count()",
        "FROM",
        "  t FINAL",
        "WHERE",
        "  x = 'it\\'s;'",
        "  AND y = $$z;$$",
        "GROUP BY",
        "  1",
        "SETTINGS",
        "  max_threads = 2",
      ].join("\n"),
    },
    "leaves formatted text as it is": {
      dialect: "postgresql",
      sql: "SELECT\n  1",
      want: "SELECT\n  1",
    },
  };
  for (const [name, { dialect, sql, want }] of Object.entries(cases)) {
    it(name, () => {
      expect(formatSql(sql, dialect)).toBe(want);
    });
  }

  it("refuses a dialect it has no formatter for", () => {
    for (const dialect of ["", "nonesuch", "toString"]) {
      expect(canFormat(dialect)).toBe(false);
      expect(() => formatSql("select 1", dialect)).toThrow("no formatter");
    }
  });

  it("refuses text it cannot read, with the reason on one line", () => {
    const refusals: Record<string, RegExp> = {
      "select 'unterminated": /^Parse error: Unexpected "'untermina" at line 1 column 8$/,
      "select * from t where (a = 1": /^Parse error at token: «EOF» at line 1 column 29$/,
    };
    for (const [sql, reason] of Object.entries(refusals)) {
      expect(() => formatSql(sql, "postgresql")).toThrow(reason);
    }
  });
});
