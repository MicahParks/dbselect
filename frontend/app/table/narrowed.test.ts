import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { CellClass, TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { conditionBox, narrowed, withLines } from "./rows-filter";

/**
 * Each engine's file holds the cells its servers show, which its integration test reads, and the condition the page
 * makes of each, which that test finds the cell's row by. UPDATE_PARITY=1 rewrites the conditions from the page's.
 */
const files = import.meta.glob("../../../internal/engine/*/testdata/conditions.json", {});

interface Shown {
  engine: keyof typeof Engine;
  column: string;
  dataType: string;
  category: keyof typeof TypeCategory;
  enumLabels?: string[];
  comment?: string;
  equalSchema?: string;
  value: string;
  class?: keyof typeof CellClass;
  condition: string | null;
}

function conditionOf({
  engine,
  column,
  category,
  value,
  class: is,
  ...typed
}: Shown): string | null {
  const of = { ...typed, name: column, category: TypeCategory[category] };
  const box = conditionBox(Engine[engine]);
  return narrowed(Engine[engine], box, "", of, value, CellClass[is ?? "UNSPECIFIED"]) ?? null;
}

describe.each(Object.keys(files))("%s", (name) => {
  const file = join(import.meta.dirname, name);
  const read = () => JSON.parse(readFileSync(file, "utf8")) as Shown[];
  if (process.env.UPDATE_PARITY) {
    const cells = read().map((c) => ({ ...c, condition: conditionOf(c) }));
    writeFileSync(file, JSON.stringify(cells, null, 2) + "\n");
  }
  it.each(read())("$engine $dataType $value", (c) => {
    expect(conditionOf(c)).toBe(c.condition);
  });
});

describe("narrowed", () => {
  const added = (engine: Engine, current: string, value: string | null | undefined) =>
    narrowed(engine, conditionBox(engine), current, { name: "a" }, value);

  it("keeps a condition it is added to whole", () => {
    expect(added(Engine.SQLITE, "b = 1", "x")).toBe(`b = 1 AND "a" = 'x'`);
    expect(added(Engine.SQLITE, "b = 1 OR c = 2", "x")).toBe(`(b = 1 OR c = 2) AND "a" = 'x'`);
  });
  it("tells a NULL from a field that its item lacks", () => {
    expect(added(Engine.POSTGRESQL, "", null)).toBe('"a" IS NULL');
    expect(added(Engine.DYNAMODB, "", null)).toBe('"a" IS NULL');
    expect(added(Engine.DYNAMODB, "", undefined)).toBe('"a" IS MISSING');
  });
  it("is undefined for a value too long for a statement", () => {
    expect(added(Engine.CLICKHOUSE, "", "x".repeat(50_000))).toBeDefined();
    expect(added(Engine.CLICKHOUSE, "", "x".repeat(50_001))).toBeUndefined();
  });
});

describe("withLines", () => {
  const before = "a = 'one\ntwo\r\nthree'";
  it.each([
    ["nothing typed", "a = 'onetwothree'", before],
    ["typed at the end", "a = 'onetwothree' AND b", `${before} AND b`],
    ["typed at the start", "b AND a = 'onetwothree'", `b AND ${before}`],
    ["typed between", "a = 'onetw-othree'", "a = 'one\ntw-o\r\nthree'"],
    ["taken out", "a = 'onethree'", "a = 'one\nthree'"],
    ["all taken out", "", ""],
    ["another text", "b", "b"],
  ])("%s", (_, typed, after) => {
    expect(withLines(before, typed)).toBe(after);
  });
  it("leaves a text of one line as typed", () => {
    expect(withLines("a = 1", "a = 12")).toBe("a = 12");
  });
});
