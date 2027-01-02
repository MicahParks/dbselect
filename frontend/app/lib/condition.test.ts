import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { equalTo, type NamedColumn } from "./condition";

describe("equalTo on PostgreSQL", () => {
  const { ARRAY, JSON, NUMBER, TEXT } = TypeCategory;
  // Each is the condition with a bare =, then that where another = may be taken for the column's own.
  const conditions: [dataType: string, category: TypeCategory, schema: string, string, string][] = [
    ["text", TEXT, "pg_catalog", `"c" = 'x'`, `"c" OPERATOR(pg_catalog.=) 'x'`],
    ["pg_catalog.text[]", ARRAY, "pg_catalog", `"c" = 'x'`, `"c" OPERATOR(pg_catalog.=) 'x'`],
    ["ext.citext", TEXT, "ext", `"c" = 'x'`, `"c" OPERATOR(ext.=) 'x'`],
    ["citext", TEXT, "My Types", `"c" = 'x'`, `"c" OPERATOR("My Types".=) 'x'`],
    [
      "json",
      JSON,
      "pg_catalog",
      `"c"::text = 'x'`,
      `"c"::pg_catalog.text OPERATOR(pg_catalog.=) 'x'`,
    ],
    [
      "ext.cube",
      TypeCategory.OTHER,
      "ext",
      `"c"::text = 'x'`,
      `"c"::pg_catalog.text OPERATOR(pg_catalog.=) 'x'`,
    ],
    [
      "regclass",
      NUMBER,
      "pg_catalog",
      `"c" = 'x'::regclass`,
      `"c" OPERATOR(pg_catalog.=) 'x'::pg_catalog.regclass`,
    ],
    [
      "pg_catalog.regtype",
      NUMBER,
      "pg_catalog",
      `"c" = 'x'::regtype`,
      `"c" OPERATOR(pg_catalog.=) 'x'::pg_catalog.regtype`,
    ],
  ];
  it.each(conditions)("%s", (dataType, category, equalSchema, bare, named) => {
    const column: NamedColumn = { name: "c", dataType, category };
    expect(equalTo(Engine.POSTGRESQL, column, "x")).toBe(bare);
    expect(equalTo(Engine.POSTGRESQL, { ...column, equalSchema: "" }, "x")).toBe(bare);
    expect(equalTo(Engine.POSTGRESQL, { ...column, equalSchema }, "x")).toBe(named);
  });
});
