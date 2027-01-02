import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import {
  IndexAction,
  IndexFindingKind,
  IndexFindingSchema,
  IndexReportSchema,
  IndexReportStep,
  IndexStatementForm,
  type IndexSuggestions,
  IndexSuggestionsSchema,
  QueryStatisticSchema,
  ReportGapSchema,
} from "~/gen/dbselect/v1/index_report_pb";
import {
  commented,
  countsOf,
  fileName,
  fileText,
  gapTitle,
  keyOf,
  matches,
  millisText,
  openedText,
  partText,
  outcomeText,
  sectionsOf,
  sharedCautions,
  shareOf,
  sortedQueries,
  statementOf,
  toPlan,
} from "./model";

const at = (iso: string) => ({ seconds: BigInt(Date.parse(iso) / 1000), nanos: 0 });

function finding(init: MessageInitShape<typeof IndexFindingSchema>) {
  return create(IndexFindingSchema, { schema: "public", table: "orders", ...init });
}

const drop = finding({
  kind: IndexFindingKind.UNUSED,
  index: "orders_note",
  statements: [
    {
      form: IndexStatementForm.PLAIN,
      action: IndexAction.DROP,
      sql: 'DROP INDEX "public"."orders_note";',
      undo: "CREATE INDEX orders_note ON public.orders USING btree (note);\nCOMMENT ON INDEX public.orders_note IS 'x';",
    },
    {
      form: IndexStatementForm.CONCURRENTLY,
      action: IndexAction.DROP,
      sql: 'DROP INDEX CONCURRENTLY "public"."orders_note";',
      undo: "CREATE INDEX CONCURRENTLY orders_note ON public.orders USING btree (note);",
    },
  ],
});
const make = finding({
  kind: IndexFindingKind.FOREIGN_KEY,
  index: "orders_customer_id_idx",
  columns: ["customer_id"],
  foreignKeys: ["orders_customer\nDROP TABLE orders; --"],
  statements: [
    {
      form: IndexStatementForm.PLAIN,
      action: IndexAction.CREATE,
      sql: 'CREATE INDEX "orders_customer_id_idx" ON "public"."orders" ("customer_id");',
      undo: 'DROP INDEX "public"."orders_customer_id_idx";',
    },
  ],
});
const early = finding({ kind: IndexFindingKind.UNUSED, index: "orders_new", early: true });
const report = create(IndexReportSchema, {
  readTime: at("2026-06-01T12:00:00Z"),
  indexUse: { kept: true, read: true, sinceTime: at("2026-03-03T12:00:00Z") },
  findings: [drop, early, make],
});
const query = create(QueryStatisticSchema, {
  id: "1",
  query: "SELECT *\nFROM orders\r\nWHERE id = $1; DELETE FROM orders",
  calls: 3n,
  totalMillis: 252_000,
  meanMillis: 84_000,
});

const candidate = finding({
  kind: IndexFindingKind.MISSING,
  index: "orders_customer_id_idx",
  columns: ["customer_id"],
  reasons: ["customer_id is compared with one value.\nDROP TABLE orders;"],
  queries: [
    {
      query,
      operation: "Seq Scan",
      rowsRead: 200_000,
      rowsFound: 12,
      loops: 3,
      costBefore: 4512.4,
      costAfter: 8.44,
    },
  ],
  statements: make.statements,
});
const mismatch = finding({
  kind: IndexFindingKind.MISMATCH,
  index: "code",
  columns: ["code"],
  cautions: ["The query compares code with a number."],
  queries: candidate.queries,
});

/** statements are the lines of a file that would run. */
const statements = (text: string) =>
  text.split(/\r\n|[\n\r]/).filter((line) => line !== "" && !line.startsWith("--"));

describe("fileText", () => {
  const write = (form: IndexStatementForm, queries = [query]) =>
    fileText({
      connection: "prod\nDROP TABLE x;",
      report,
      findings: [drop, early, make],
      form,
      queries,
    });

  it("writes every CREATE before any DROP, whatever order the findings are in", () => {
    expect(statements(write(IndexStatementForm.PLAIN))).toEqual([
      'CREATE INDEX "orders_customer_id_idx" ON "public"."orders" ("customer_id");',
      'DROP INDEX "public"."orders_note";',
    ]);
  });

  it("writes the form asked for, and the plain one where a finding has none of it", () => {
    const text = write(IndexStatementForm.CONCURRENTLY);
    expect(statements(text)).toEqual([
      'CREATE INDEX "orders_customer_id_idx" ON "public"."orders" ("customer_id");',
      'DROP INDEX CONCURRENTLY "public"."orders_note";',
    ]);
    expect(text).toContain("-- CONCURRENTLY runs in no transaction");
  });

  it("follows each statement with what takes it back, as comments alone", () => {
    const text = write(IndexStatementForm.PLAIN);
    expect(text).toContain(
      [
        'DROP INDEX "public"."orders_note";',
        "-- To bring it back:",
        "-- CREATE INDEX orders_note ON public.orders USING btree (note);",
        "-- COMMENT ON INDEX public.orders_note IS 'x';",
      ].join("\n"),
    );
  });

  it("holds a statement's text only where it is asked for", () => {
    expect(write(IndexStatementForm.PLAIN)).toContain("-- WHERE id = $1; DELETE FROM orders");
    expect(write(IndexStatementForm.PLAIN, [])).not.toContain("DELETE");
  });

  it("writes an index that two findings need once, with what each says", () => {
    const text = fileText({
      connection: "prod",
      report,
      findings: [make, candidate, mismatch],
      form: IndexStatementForm.PLAIN,
      queries: [],
    });
    expect(statements(text)).toEqual([make.statements[0]!.sql]);
    expect(text).toContain("no index for orders_customer");
    expect(text).toContain(
      [
        "-- Untested candidate, from the plan of a query: public.orders (customer_id)",
        "-- customer_id is compared with one value.",
        "-- DROP TABLE orders;",
        "-- Seq Scan reads 200,000 rows to find 12, 3 times a call; estimated cost 4,512, and 8.4 with the index",
      ].join("\n"),
    );
    expect(text).not.toContain("SELECT");
  });

  it("never calls a drop safe", () => {
    expect(write(IndexStatementForm.PLAIN)).not.toMatch(/safe|recommend|should/i);
  });
});

it("comments every line, by any line break", () => {
  expect(commented("a\nb\r\nc\rd\u2028e\n")).toBe("-- a\n-- b\n-- c\n-- d\n-- e\n--");
});

it("names the file by its connection and the day", () => {
  expect(fileName("prod/eu", new Date(2026, 0, 9))).toBe("index-report-prod-eu-2026-01-09.sql");
});

describe("sectionsOf", () => {
  const ids = (engine: Engine, of = report) => sectionsOf(of, engine, () => true).map((s) => s.id);
  it("says whether the missing indexes are the server's own or come from plans", () => {
    const none = (engine: Engine, suggested?: IndexSuggestions) =>
      sectionsOf(report, engine, () => true, suggested).find((s) => s.id === "missing")?.none;
    expect(none(Engine.SQLSERVER)).toBe("SQL Server suggests no index.");
    expect(none(Engine.POSTGRESQL)).toBe("");
  });
  it("never calls queries that could not be judged a database that lacks no index", () => {
    const q = { query: "SELECT 1" };
    const said = (found: Parameters<typeof create<typeof IndexSuggestionsSchema>>[1]) =>
      outcomeText(create(IndexSuggestionsSchema, found));
    expect(said({ planned: 2, passed: [{ reason: "r", queries: [q, q] }] })).toBe(
      "Planned 2 queries. Nothing is suggested: all 2 queries were passed over, and why is below.",
    );
    expect(said({ planned: 1 })).toBe("Planned 1 query. No index was found missing.");
    expect(
      said({ planned: 3, findings: [candidate], passed: [{ reason: "r", queries: [q] }] }),
    ).toBe("Planned 3 queries: 1 finding, 1 query passed over.");
  });
  it("lists what plans lack, and a comparison no index serves, as missing", () => {
    const found = create(IndexSuggestionsSchema, { findings: [candidate, mismatch] });
    const missing = sectionsOf(report, Engine.MYSQL, () => true, found).at(-1);
    expect(missing?.findings).toEqual([candidate, mismatch]);
    expect(new Set([candidate, mismatch, { ...mismatch, columns: ["sku"] }].map(keyOf)).size).toBe(
      3,
    );
  });
  it("draws no list of unused indexes where nothing is counted", () => {
    const sqlite = create(IndexReportSchema, { indexUse: { kept: false } });
    expect(ids(Engine.SQLITE, sqlite)).toEqual(["covered", "keys", "missing"]);
  });
  it("draws the invalid ones where there are any", () => {
    const invalid = finding({ kind: IndexFindingKind.INVALID, index: "x" });
    expect(ids(Engine.POSTGRESQL, create(IndexReportSchema, { findings: [invalid] }))).toContain(
      "invalid",
    );
  });
  it("does not call every index used where its use was not read", () => {
    const unread = create(IndexReportSchema, { indexUse: { kept: true, read: false } });
    expect(sectionsOf(unread, Engine.MYSQL, () => true)[0]?.none).toMatch(/was not read/);
  });
});

it("says what part of all queries' time a finding's queries take", () => {
  expect(shareOf(candidate, 504_000)).toBe(0.5);
  expect(shareOf(candidate, 0)).toBeUndefined();
  expect([0.5, 0.0004, 0, 1.2].map(partText)).toEqual(["50%", "less than 1%", "0%", "100%"]);
});

it("plans the slowest queries that an index may help", () => {
  const of = (query: string, totalMillis: number) =>
    create(QueryStatisticSchema, { id: query, query, totalMillis });
  const many = Array.from({ length: 12 }, (_, i) => of(`SELECT ${i}`, i));
  const others = ["COMMIT", "INSERT INTO t SELECT 1", "-- SELECT\nVACUUM", "CREATE INDEX x"];
  const queries = [...others.map((q) => of(q, 500)), of("/* app */ -- x\n(select 1)", 99), ...many];
  const ids = toPlan(queries).map((q) => q.id);
  expect(ids).toHaveLength(10);
  expect(ids.slice(0, 2)).toEqual(["/* app */ -- x\n(select 1)", "SELECT 11"]);
});

it("finds a finding by its table, its index, a column, or a key", () => {
  expect(matches(make, " PUBLIC.ORDERS ")).toBe(true);
  expect(matches(make, "customer_id")).toBe(true);
  expect(matches(drop, "customer")).toBe(false);
});

it("lifts a caution every finding of a list has, and none of a list of one", () => {
  const said = (index: string, held: string, cautions: string[]) =>
    finding({ kind: IndexFindingKind.UNUSED, index, held, cautions });
  const a = said("a", "Young.", ["No date."]);
  expect(sharedCautions([a, said("b", "Young.", ["No date.", "Hidden."])])).toEqual([
    "Young.",
    "No date.",
  ]);
  expect(sharedCautions([a, said("c", "", ["No date."])])).toEqual(["No date."]);
  expect(sharedCautions([a])).toEqual([]);
});

it("counts what the checked findings come to", () => {
  const picked = [drop, make].map((f) => statementOf(f, IndexStatementForm.PLAIN)!);
  expect(countsOf(picked)).toEqual({ creates: 1, changes: 0, drops: 1 });
  expect(statementOf(early, IndexStatementForm.PLAIN)).toBeUndefined();
});

it("orders the slowest statements by any of their figures", () => {
  const often = create(QueryStatisticSchema, {
    id: "2",
    calls: 900n,
    totalMillis: 90,
    meanMillis: 0.1,
  });
  const ids = (key: "total" | "mean" | "calls", down = true) =>
    sortedQueries([often, query], { key, down }).map((q) => q.id);
  expect(ids("total")).toEqual(["1", "2"]);
  expect(ids("mean", false)).toEqual(["2", "1"]);
  expect(ids("calls")).toEqual(["2", "1"]);
});

it("opens a statement as its server can plan it", () => {
  expect(openedText(query, Engine.POSTGRESQL, "17.2")).toMatch(/^EXPLAIN \(GENERIC_PLAN\) SELECT/);
  expect(openedText(query, Engine.POSTGRESQL, "15.1")).toMatch(/^SELECT/);
  const sampled = create(QueryStatisticSchema, { query: "SELECT ?", sample: "SELECT 5" });
  expect(openedText(sampled, Engine.MYSQL, "8.4")).toBe("SELECT 5");
});

it("says which part was not read, and where", () => {
  const gap = (step: IndexReportStep, server = "") =>
    gapTitle(create(ReportGapSchema, { step, server }));
  expect(gap(IndexReportStep.INDEX_USE)).toBe("Index use was not read");
  expect(gap(IndexReportStep.QUERIES)).toBe("Slow queries were not read");
  expect(gap(IndexReportStep.REPLICA, "reports")).toBe("Index use on reports was not read");
  expect(gap(IndexReportStep.REPLICA)).toBe("The list of replicas was not read");
});

it("keeps a short time's fraction", () => {
  expect(millisText(0.0421)).toBe("0.042 ms");
  expect(millisText(252_000)).toBe("4 min 12 s");
});
