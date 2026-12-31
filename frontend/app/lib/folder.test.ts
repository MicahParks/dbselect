import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ChartSchema } from "~/gen/dbselect/v1/chart_pb";
import { bearable, pathFor, rememberRan, stemOf, subfolderOf, takenBy, waits } from "./folder";

describe("stemOf", () => {
  // The server's own cases (internal/folder/format_test.go): the dialog shows the name the server gives.
  it.each([
    ["Monthly revenue", "monthly-revenue"],
    ["Q3: revenue/costs", "q3-revenue-costs"],
    ["  --Spaces--  ", "spaces"],
    ["../../etc/passwd", "etc-passwd"],
    ["CON", "con-query"],
    ["lpt1", "lpt1-query"],
    ["Umsätze", "umsätze"],
    ["Umsa\u0308tze", "umsätze"],
    ["売上", "売上"],
    ["!?", ""],
    ["long ".repeat(40), "long-".repeat(12).slice(0, -1)],
  ])("names %j as the server does", (name, stem) => {
    expect(stemOf(name, "query")).toBe(stem);
  });
});

describe("a new file's path", () => {
  it("is under its kind's folder and the subfolder", () => {
    expect(pathFor("queries", "Q3: costs", " finance / eu ")).toBe(
      "queries/finance/eu/q3-costs.sql",
    );
    expect(pathFor("charts", "Costs", "")).toBe("charts/costs.json");
    expect(pathFor("charts", "?", "eu")).toBe("");
    expect(subfolderOf("queries/finance/eu/q3-costs.sql")).toBe("finance/eu");
    expect(subfolderOf("queries/q3-costs.sql")).toBe("");
  });

  it("is taken by the same file, and by one its capitals alone tell apart", () => {
    const there = ["queries/Monthly.sql", "queries/now.sql"];
    expect(takenBy("queries/now.sql", there)).toBe("now.sql is already there.");
    expect(takenBy("queries/monthly.sql", there)).toMatch(/^Monthly\.sql is there, and on Windows/);
    expect(takenBy("queries/other.sql", there)).toBe("");
  });

  it("says which names no file can bear", () => {
    expect(bearable("Monthly revenue")).toBe(true);
    expect(bearable("Q3: revenue/costs")).toBe(false);
  });
});

describe("a chart kept as a file", () => {
  const chart = (sql: string, filed = true) =>
    create(ChartSchema, {
      id: "charts/a.json",
      sql,
      ...(filed ? { file: { revision: sql } } : {}),
    });

  it("waits once its statement is not the one that ran here", () => {
    expect(waits(chart("SELECT 1"), false)).toBe(false);
    expect(waits(chart("SELECT 1"), true)).toBe(true);
    rememberRan(chart("SELECT 1"));
    expect(waits(chart("SELECT 1"), true)).toBe(false);
    expect(waits(chart("DROP TABLE t"), false)).toBe(true);
    rememberRan(chart("DROP TABLE t"));
    expect(waits(chart("DROP TABLE t"), false)).toBe(false);
    expect(waits(chart("SELECT 1"), false)).toBe(true);
  });

  it("waits by its file where the statement is long", () => {
    const long = (end: string) => chart(`SELECT '${"x".repeat(5000)}${end}'`);
    rememberRan(long("a"));
    expect(waits(long("a"), false)).toBe(false);
    expect(waits(long("b"), false)).toBe(true);
  });

  it("never waits where the config file keeps it", () => {
    expect(waits(chart("DROP TABLE t", false), true)).toBe(false);
  });
});
