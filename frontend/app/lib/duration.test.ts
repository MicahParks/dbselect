import { create } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { durationMs, durationText, parseDurationText } from "./duration";

const ms = (value: number) =>
  create(DurationSchema, {
    seconds: BigInt(Math.floor(value / 1000)),
    nanos: (value % 1000) * 1_000_000,
  });

describe("durationText", () => {
  it.each([
    [30_000, "30s"],
    [120_000, "2m"],
    [3_600_000, "1h"],
    [5_400_000, "1h30m"],
    [150_000, "2m30s"],
    [1_500, "1s500ms"],
    [250, "250ms"],
    [0, "0s"],
  ])("writes %i ms as %s", (value, want) => {
    expect(durationText(ms(value))).toBe(want);
  });

  it("writes a setting the server left out as zero", () => {
    expect(durationText(undefined)).toBe("0s");
  });
});

describe("parseDurationText", () => {
  it.each([
    ["30s", 30_000],
    ["2m", 120_000],
    ["1h", 3_600_000],
    ["1h30m", 5_400_000],
    ["90m", 5_400_000],
    ["1.5h", 5_400_000],
    ["500ms", 500],
    ["1s500ms", 1_500],
    ["  10s ", 10_000],
    ["0s", 0],
  ])("reads %s", (text, want) => {
    const parsed = parseDurationText(text);
    expect(parsed && durationMs(parsed)).toBe(want);
  });

  it.each(["", "30", "soon", "-5s", "5 m", "1d", "m", "5s later"])("refuses %j", (text) => {
    expect(parseDurationText(text)).toBeUndefined();
  });

  it("reads back what durationText writes", () => {
    for (const value of [1, 999, 1_000, 61_000, 3_661_001]) {
      const parsed = parseDurationText(durationText(ms(value)));
      expect(parsed && durationMs(parsed)).toBe(value);
    }
  });
});
