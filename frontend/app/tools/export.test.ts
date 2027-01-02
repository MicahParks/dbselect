import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { ExportFormat, ExportQueryResponseSchema } from "~/gen/dbselect/v1/dbselect_service_pb";
import {
  exportName,
  formatsOf,
  idle,
  narrowed,
  ranStatement,
  reduce,
  requestOf,
  shownText,
  waitsFor,
  type Options,
  type Statement,
  type Run,
} from "./export";
import { running, type Step } from "./lifecycle";

type Event = Parameters<typeof reduce>[1];

const [csv, json, parquet, sql] = formatsOf(Engine.POSTGRESQL) as [
  Options["format"],
  Options["format"],
  Options["format"],
  Options["format"],
];

function options(change: Partial<Options> = {}): Options {
  return { format: csv, table: "table", path: "/tmp/rows.csv", chosen: "", ...change };
}

describe("formatsOf", () => {
  it("offers INSERT statements to an engine whose SQL takes them alone", () => {
    const tests: Record<string, { engine: Engine; want: string[] }> = {
      PostgreSQL: {
        engine: Engine.POSTGRESQL,
        want: ["CSV .csv", "JSON .json", "Parquet .parquet", "SQL .sql"],
      },
      "SQL Server": {
        engine: Engine.SQLSERVER,
        want: ["CSV .csv", "JSON .json", "Parquet .parquet", "SQL .sql"],
      },
      MongoDB: {
        engine: Engine.MONGODB,
        want: ["CSV .csv", "Extended JSON .json", "Parquet .parquet"],
      },
      Redis: { engine: Engine.REDIS, want: ["CSV .csv", "JSON .json", "Parquet .parquet"] },
      Elasticsearch: {
        engine: Engine.ELASTICSEARCH,
        want: ["CSV .csv", "JSON .json", "Parquet .parquet"],
      },
      OpenSearch: {
        engine: Engine.OPENSEARCH,
        want: ["CSV .csv", "JSON .json", "Parquet .parquet"],
      },
    };
    for (const [name, tt] of Object.entries(tests)) {
      expect(
        formatsOf(tt.engine).map((f) => `${f.label} ${f.extension}`),
        name,
      ).toEqual(tt.want);
    }
    expect([csv.format, json.format, parquet.format, sql.format]).toEqual([
      ExportFormat.CSV,
      ExportFormat.JSON,
      ExportFormat.PARQUET,
      ExportFormat.SQL,
    ]);
  });
});

describe("exportName", () => {
  it("names the file by the database, the day, and the format", () => {
    const day = new Date(2026, 10, 9);
    const tests: Record<string, { database: string; extension: string; want: string }> = {
      "a database": { database: "shop", extension: ".csv", want: "shop-2026-11-09-rows.csv" },
      "a file": {
        database: "/data/notes.db",
        extension: ".sql",
        want: "notes-2026-11-09-rows.sql",
      },
      "no database": { database: "", extension: ".json", want: "database-2026-11-09-rows.json" },
    };
    for (const [name, tt] of Object.entries(tests)) {
      expect(exportName(tt.database, tt.extension, day), name).toBe(tt.want);
    }
  });
});

describe("ranStatement", () => {
  it("is the run's SQL with the statement picked by where it starts, counted in code points", () => {
    const text = "SELECT '😀'; SELECT 2 AS b;";
    expect(ranStatement(text, { offset: 12, length: 13 })).toEqual({
      sql: text,
      cursor: 12,
      text: "SELECT 2 AS b",
    });
  });
  it("shows the statement where it is known, and SQL that is all of what runs", () => {
    const tests: Record<string, { statement: Parameters<typeof shownText>[0]; want?: string }> = {
      "a statement of a run": { statement: { sql: "a; b", cursor: 3, text: "b" }, want: "b" },
      "a selection": { statement: { sql: "SELECT 1" }, want: "SELECT 1" },
      "the statement at the cursor": { statement: { sql: "a; b", cursor: 3 } },
    };
    for (const [name, tt] of Object.entries(tests)) {
      expect(shownText(tt.statement), name).toBe(tt.want);
    }
  });
});

describe("waitsFor", () => {
  it("says what the export still needs", () => {
    const tests: Record<string, { options: Options; picks: boolean; want: string }> = {
      "nothing more": { options: options(), picks: false, want: "" },
      "a path, typed": {
        options: options({ path: "  " }),
        picks: false,
        want: "Name the file to export to.",
      },
      "a path, chosen": {
        options: options({ path: "" }),
        picks: true,
        want: "Choose the file to export to.",
      },
      "a table for the INSERT statements": {
        options: options({ format: sql, table: " " }),
        picks: false,
        want: "Name the table the INSERT statements fill.",
      },
      "no table for a CSV file": { options: options({ table: "" }), picks: false, want: "" },
    };
    for (const [name, tt] of Object.entries(tests)) {
      expect(waitsFor(tt.options, tt.picks), name).toBe(tt.want);
    }
  });
});

describe("narrowed", () => {
  it("tells some of a file's rows from all of them", () => {
    const rows = { schema: "main", name: "orders" };
    const tests: Record<string, { statement: Statement; want: boolean }> = {
      "a statement": { statement: { sql: "SELECT 1" }, want: false },
      "every row": {
        statement: { sql: "", rows: { ...rows, filters: [], where: "" } },
        want: false,
      },
      "a search": {
        statement: {
          sql: "",
          rows: { ...rows, filters: [{ match: { case: "contains", value: "a" } }] },
        },
        want: true,
      },
      "a condition": { statement: { sql: "", rows: { ...rows, where: "id = 1" } }, want: true },
    };
    for (const [name, tt] of Object.entries(tests)) {
      expect(narrowed(tt.statement), name).toBe(tt.want);
    }
  });
});

describe("requestOf", () => {
  const statement = { sql: "SELECT 1; SELECT 2", cursor: 10, text: "SELECT 2" };
  it("asks for the statement at the cursor, in the format, at the path trimmed", () => {
    expect(requestOf("c1", "q1", statement, options({ path: " /tmp/rows.csv " }))).toEqual({
      connectionId: "c1",
      queryId: "q1",
      sql: "SELECT 1; SELECT 2",
      cursor: 10,
      path: "/tmp/rows.csv",
      overwrite: false,
      format: ExportFormat.CSV,
      table: "",
      writesConfirmed: false,
      parameters: [],
      asWritten: false,
    });
  });
  it("says the customer confirmed the writes only when they did", () => {
    expect(requestOf("c1", "q1", statement, options()).writesConfirmed).toBe(false);
    expect(requestOf("c1", "q1", statement, options(), true).writesConfirmed).toBe(true);
  });
  it("replaces a file only at the path the save dialog gave", () => {
    const tests: Record<string, { options: Options; want: boolean }> = {
      "a path typed": { options: options(), want: false },
      "the path chosen": { options: options({ chosen: "/tmp/rows.csv" }), want: true },
      "a path typed over the one chosen": {
        options: options({ path: "/tmp/other.csv", chosen: "/tmp/rows.csv" }),
        want: false,
      },
    };
    for (const [name, tt] of Object.entries(tests)) {
      expect(requestOf("c1", "q1", statement, tt.options).overwrite, name).toBe(tt.want);
    }
  });
  it("names the table for INSERT statements alone, and no cursor for SQL that is one statement", () => {
    const request = requestOf(
      "c1",
      "q1",
      { sql: "SELECT 1" },
      options({ format: sql, table: ' "shop"."orders" ' }),
    );
    expect([request.table, request.format, request.cursor]).toEqual([
      '"shop"."orders"',
      ExportFormat.SQL,
      undefined,
    ]);
  });
});

function progress(rows: bigint, bytes: bigint) {
  return create(ExportQueryResponseSchema, {
    event: { case: "progress", value: { rows, bytes } },
  });
}

function done(rows: bigint, bytes: bigint, path: string) {
  return create(ExportQueryResponseSchema, {
    event: { case: "done", value: { rows, bytes, path, durationMillis: 5n } },
  });
}

function through(steps: Event[]): Run {
  return steps.reduce(reduce, idle);
}

describe("an export's run", () => {
  const begun: Event[] = [{ type: "start", time: 1000 }];
  const closed = (cancelled = false, error?: unknown): Step<never> => ({
    type: "closed",
    time: 4000,
    cancelled,
    error,
  });
  const refused = new Error("the file already exists");

  it("counts the rows and bytes written as its events come", () => {
    const run = through([
      ...begun,
      { type: "events", events: [progress(256n, 4096n), progress(512n, 8192n)] },
    ]);
    expect(run).toEqual({
      phase: "running",
      rows: 512n,
      bytes: 8192n,
      startTime: 1000,
      endTime: 1000,
    });
    expect(running(run)).toBe(true);
    expect(running(through([...begun, { type: "cancelling" }]))).toBe(true);
  });

  it("ends done, failed, or cancelled", () => {
    const whole: Event = { type: "events", events: [done(3000n, 65536n, "/tmp/rows.csv")] };
    const tests: Record<string, { steps: Event[]; want: Partial<Run> }> = {
      "done, with the file and its size": {
        steps: [{ type: "events", events: [progress(256n, 4096n)] }, whole, closed()],
        want: { phase: "done", rows: 3000n, bytes: 65536n, path: "/tmp/rows.csv", endTime: 4000 },
      },
      "a refusal failed, with its words": {
        steps: [closed(false, refused)],
        want: { phase: "failed", error: refused, rows: 0n },
      },
      "a stream that only stops failed": { steps: [closed()], want: { phase: "failed" } },
      "cancelled, keeping what it had counted": {
        steps: [
          { type: "events", events: [progress(256n, 4096n)] },
          { type: "cancelling" },
          closed(true, refused),
        ],
        want: { phase: "cancelled", rows: 256n },
      },
      "cancelled too late: the file was in place": {
        steps: [{ type: "cancelling" }, whole, closed(true, refused)],
        want: { phase: "done", error: undefined, path: "/tmp/rows.csv" },
      },
    };
    for (const [name, tt] of Object.entries(tests)) {
      const run = through([...begun, ...tt.steps]);
      expect(run, name).toMatchObject(tt.want);
      expect(run.path !== undefined, name).toBe(run.phase === "done");
      expect(running(run), name).toBe(false);
    }
  });

  it("starts afresh each time, and goes back to nothing when asked", () => {
    const again = through([...begun, { type: "events", events: [progress(1n, 1n)] }, ...begun]);
    expect(again).toEqual({ ...idle, phase: "running", startTime: 1000, endTime: 1000 });
    expect(through([...begun, { type: "reset" }])).toEqual(idle);
  });
});
