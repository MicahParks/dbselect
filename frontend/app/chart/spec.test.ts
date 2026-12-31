import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ChartSpecSchema, ChartType, LineShape, NumberStyle } from "~/gen/dbselect/v1/chart_pb";
import { date, number, spec, text } from "./fixtures";
import {
  PALETTE,
  canStack,
  columnsDrawn,
  fitted,
  guessSpec,
  problemOf,
  specInit,
  specOf,
  withStyle,
  withType,
  withY,
} from "./spec";

describe("guessSpec", () => {
  it("puts the first label column across and the number columns up", () => {
    expect(guessSpec([number("id"), text("name"), number("score"), number("age")])).toEqual(
      spec({ x: "name", y: ["id", "score", "age"] }),
    );
  });

  it("draws a line over a date", () => {
    expect(guessSpec([date("day"), number("signups")])?.type).toBe(ChartType.LINE);
  });

  it("labels by the first column when every column is a number", () => {
    expect(guessSpec([number("id"), number("score")])).toMatchObject({ x: "id", y: ["score"] });
  });

  it("takes no more number columns than there are colors", () => {
    const columns = [text("name"), ...Array.from({ length: 9 }, (_, i) => number(`n${i}`))];
    expect(guessSpec(columns)?.y).toHaveLength(PALETTE.length);
  });

  it.each([
    ["no number column", [text("a"), text("b")]],
    ["one column", [number("n")]],
    ["no columns", []],
  ])("has nothing to draw with %s", (_, columns) => {
    expect(guessSpec(columns)).toBeUndefined();
  });
});

describe("withType and withY", () => {
  const two = spec({ y: ["revenue", "cost"], stacked: true, horizontal: true });

  it("gives a pie one number column and no series", () => {
    expect(withType(two, ChartType.PIE)).toMatchObject({ y: ["revenue"], stacked: false });
    expect(withType(spec({ series: "region" }), ChartType.DOUGHNUT).series).toBe("");
    expect(withType(two, ChartType.POLAR_AREA).y).toEqual(["revenue"]);
  });

  it("keeps bars sideways and nothing else", () => {
    expect(withType(two, ChartType.BAR).horizontal).toBe(true);
    expect(withType(two, ChartType.LINE)).toMatchObject({ horizontal: false, stacked: true });
  });

  it("stacks only bars, lines, and areas of more than one dataset", () => {
    expect(canStack(spec({}))).toBe(false);
    expect(canStack(spec({ series: "region" }))).toBe(true);
    expect(withType(two, ChartType.SCATTER).stacked).toBe(false);
    expect(withType(two, ChartType.RADAR).stacked).toBe(false);
    expect(withY(two, ["revenue"]).stacked).toBe(false);
  });

  it("drops the series when a second number column is picked", () => {
    expect(withY(spec({ series: "region" }), ["revenue", "cost"]).series).toBe("");
  });

  it("keeps a pie's latest pick", () => {
    expect(withY(spec({ type: ChartType.PIE }), ["revenue", "cost"]).y).toEqual(["cost"]);
  });

  it("sizes a bubble by a number column the chart does not draw yet, and nothing else", () => {
    const columns = [number("revenue"), number("cost"), number("orders")];
    const bubble = withType(spec({ x: "revenue", y: ["cost"] }), ChartType.BUBBLE, columns);
    expect(bubble.size).toBe("orders");
    expect(withType(bubble, ChartType.SCATTER).size).toBe("");
  });
});

describe("fitted", () => {
  const mixed = withStyle(
    withStyle(spec({ y: ["revenue", "orders"] }), "orders", {
      type: ChartType.LINE,
      rightAxis: true,
    }),
    "revenue",
    { format: { style: NumberStyle.CURRENCY, currency: "USD", unit: "", compact: false } },
  );

  it("keeps a column's style in the order of y", () => {
    expect(mixed.columns.map((c) => c.column)).toEqual(["revenue", "orders"]);
  });

  it("lets go of a column's type and axis where the chart cannot mix, and keeps its format", () => {
    const pie = withType(mixed, ChartType.PIE);
    expect(pie.columns).toEqual([
      expect.objectContaining({ column: "revenue", type: ChartType.UNSPECIFIED, rightAxis: false }),
    ]);
    expect(pie.columns[0]?.format?.currency).toBe("USD");
    const sideways = fitted({ ...mixed, horizontal: true });
    expect(sideways.columns.map((c) => [c.type, c.rightAxis])).toEqual([
      [ChartType.UNSPECIFIED, false],
      [ChartType.UNSPECIFIED, false],
    ]);
  });

  it("keeps one column on the left", () => {
    const right = withStyle(mixed, "revenue", { rightAxis: true });
    expect(right.columns.every((c) => !c.rightAxis)).toBe(true);
  });

  it("lets go of the right axis and its references with its last column", () => {
    const s = {
      ...mixed,
      rightAxis: { title: "Orders", log: true },
      references: [
        { label: "", rightAxis: true, value: 1 },
        { label: "", rightAxis: false, value: 2 },
      ],
    };
    const left = withStyle(s, "orders", { rightAxis: false });
    expect(left.rightAxis).toEqual({ title: "", log: false });
    expect(left.references.map((r) => r.value)).toEqual([2]);
  });

  it("keeps a radar's spokes' ends and nothing else of its axes", () => {
    const s = fitted({
      ...spec({ type: ChartType.RADAR }),
      leftAxis: { title: "Score", min: 0, max: 10, log: true },
      xAxis: { title: "Month", log: false },
    });
    expect(s.leftAxis).toEqual({ title: "", min: 0, max: 10, log: false });
    expect(s.xAxis).toEqual({ title: "", log: false });
  });

  it("shapes lines only where a line is drawn, and never steps a radar", () => {
    expect(fitted(spec({ lineShape: LineShape.SMOOTH })).lineShape).toBe(LineShape.UNSPECIFIED);
    expect(fitted({ ...mixed, lineShape: LineShape.STEPPED }).lineShape).toBe(LineShape.STEPPED);
    expect(fitted(spec({ type: ChartType.RADAR, lineShape: LineShape.STEPPED })).lineShape).toBe(
      LineShape.UNSPECIFIED,
    );
  });
});

describe("columnsDrawn", () => {
  const columns = [text("region"), text("email"), number("revenue"), number("cost"), text("note")];

  it.each([
    ["the labels and the values", spec({ x: "region" }), [0, 2]],
    [
      "a split and a tooltip's columns",
      spec({ x: "region", series: "note", tooltip: ["cost"] }),
      [0, 2, 3, 4],
    ],
    ["one the result lacks left out", spec({ x: "gone", y: ["cost"] }), [3]],
    ["a column used twice once", spec({ x: "region", tooltip: ["region", "revenue"] }), [0, 2]],
  ])("%s", (_, s, want) => {
    expect(columnsDrawn(s, columns)).toEqual(want);
  });
});

describe("problemOf", () => {
  const columns = [text("month"), number("revenue")];

  it.each([
    [spec({}), undefined],
    [spec({ x: "week" }), "The result has no column named week."],
    [spec({ y: ["profit"] }), "The result has no column named profit."],
    [spec({ series: "region" }), "The result has no column named region."],
    [spec({ tooltip: ["notes"] }), "The result has no column named notes."],
    [spec({ x: "" }), "Pick the column that labels each row."],
    [spec({ y: [] }), "Pick a number column to draw."],
    [spec({ type: ChartType.BUBBLE }), "Pick the number column that sizes each point."],
    [
      spec({ leftAxis: { title: "", min: 5, max: 5, log: false } }),
      "The left axis's min is not below its max.",
    ],
    [
      spec({ leftAxis: { title: "", min: 0, log: true } }),
      "The left axis is a log axis, which has no place for zero or less.",
    ],
  ])("%j is %s", (s, want) => {
    expect(problemOf(s, columns)).toBe(want);
  });
});

describe("specOf and specInit", () => {
  it("carries what was set, and an axis's ends only where they were", () => {
    const message = create(ChartSpecSchema, {
      type: ChartType.BAR,
      x: "month",
      y: ["revenue", "orders"],
      columns: [{ column: "orders", type: ChartType.LINE, format: { decimals: 0 } }],
      leftAxis: { min: 0 },
      references: [{ value: 1 }, { value: 1, to: 0 }],
    });
    const s = specOf(message);
    expect(s.leftAxis).toEqual({ title: "", min: 0, max: undefined, log: false });
    expect(s.columns[0]?.format?.decimals).toBe(0);
    expect(s.references.map((r) => r.to)).toEqual([undefined, 0]);
    expect(specInit(s)).toMatchObject({
      leftAxis: { min: 0 },
      xAxis: undefined,
      rightAxis: undefined,
    });
  });

  it("leaves out what draws as the default would, so two specs that draw alike compare alike", () => {
    const styled = withStyle(spec({ y: ["revenue", "orders"] }), "orders", {
      format: { style: NumberStyle.UNSPECIFIED, currency: "", unit: "", compact: false },
    });
    expect(JSON.stringify(specInit(styled))).toBe(
      JSON.stringify(specInit(spec({ y: ["revenue", "orders"] }))),
    );
  });
});
