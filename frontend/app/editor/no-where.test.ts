import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

import { sqlDialect } from "./dialects";
import { withoutWhere } from "./no-where";
import { statementsOf, tokensOf } from "./tokens";

interface Case {
  name: string;
  dialect: string;
  sql: string;
  want: string[];
}

// The server's own cases (internal/engine/writes_test.go), so the editor never says other than the server asks.
const cases = JSON.parse(
  readFileSync(new URL("../../../internal/engine/testdata/nowhere.json", import.meta.url), "utf8"),
) as Case[];

function said(dialect: string, sql: string): string[] {
  const tree = sqlDialect(dialect).language.parser.parse(sql);
  const slice = (from: number, to: number) => sql.slice(from, to);
  return statementsOf(tokensOf(tree, slice, 0, sql.length), slice, sql.length).flatMap((s) =>
    withoutWhere(s, dialect).map((n) => `${n.verb} ${n.table}${n.everyRow ? " every row" : ""}`),
  );
}

describe("withoutWhere", () => {
  it.each(cases)("$name ($dialect)", ({ dialect, sql, want }) => {
    expect(said(dialect, sql)).toEqual(want);
  });

  it("names each statement's own", () => {
    expect(
      said("PostgreSQL", "DELETE FROM a; UPDATE b SET c = 1 WHERE d; UPDATE e SET f = 1"),
    ).toEqual(["DELETE a every row", "UPDATE e every row"]);
  });

  it("says nothing of a program's body, and of what follows it again", () => {
    expect(
      said(
        "MySQL",
        "CREATE TRIGGER t AFTER INSERT ON a FOR EACH ROW BEGIN DELETE FROM b; DELETE FROM c; END; DELETE FROM d",
      ),
    ).toEqual(["DELETE d every row"]);
  });
});
