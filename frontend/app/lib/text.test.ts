import { describe, expect, it } from "vitest";

import {
  codePointIndex,
  countOf,
  formatBytes,
  lineBreak,
  withBreaksOf,
  formatDuration,
  listOf,
  sameSpot,
  utf16Index,
} from "./text";

describe("utf16Index", () => {
  it("maps code points past astral characters", () => {
    const text = "a😀b";
    expect(utf16Index(text, 0)).toBe(0);
    expect(utf16Index(text, 1)).toBe(1);
    expect(utf16Index(text, 2)).toBe(3);
    expect(utf16Index(text, 3)).toBe(4);
    expect(utf16Index(text, 10)).toBe(4);
  });
  it("round-trips with codePointIndex at every character boundary", () => {
    const text = "SELECT '😀é';";
    const length = Array.from(text).length;
    for (let cp = 0; cp <= length; cp++) {
      const units = utf16Index(text, cp);
      expect(codePointIndex(text, units)).toBe(cp);
    }
  });
});

describe("formatters", () => {
  it("formats bytes with one decimal below ten", () => {
    expect(formatBytes(999)).toBe("999 B");
    expect(formatBytes(1500)).toBe("1.5 kB");
    expect(formatBytes(25_000_000)).toBe("25 MB");
  });
  it("formats durations by magnitude", () => {
    expect(formatDuration(12)).toBe("12 ms");
    expect(formatDuration(2345)).toBe("2.35 s");
    expect(formatDuration(125_000)).toBe("2 min 5 s");
  });
});

describe("sameSpot", () => {
  const text = "select  a,b from t";
  const formatted = "SELECT\n  a,\n  b\nFROM\n  t";
  const cases: Record<string, { offset: number; want: string }> = {
    "the start": { offset: 0, want: "" },
    "inside a word": { offset: 3, want: "SEL" },
    "after a word, before the space that follows": { offset: 6, want: "SELECT" },
    "between two names": { offset: 10, want: "SELECT\n  a," },
    "the end": { offset: text.length, want: formatted },
  };
  for (const [name, { offset, want }] of Object.entries(cases)) {
    it(name, () => {
      expect(formatted.slice(0, sameSpot(text, formatted, offset))).toBe(want);
    });
  }
});

describe("countOf", () => {
  it("names one, and many by the plural given or made", () => {
    expect(countOf(1, "chart")).toBe("1 chart");
    expect(countOf(3, "chart")).toBe("3 charts");
    expect(countOf(2, "saved query", "saved queries")).toBe("2 saved queries");
  });
});

describe("listOf", () => {
  it("joins words as a sentence does", () => {
    expect(listOf(["a"])).toBe("a");
    expect(listOf(["a", "b"])).toBe("a and b");
    expect(listOf(["a", "b", "c"])).toBe("a, b, and c");
  });
});

describe("withBreaksOf", () => {
  const cases: Record<string, { from: string; edited: string; want: string; breaks?: string }> = {
    "all CRLF": {
      from: "a\r\nb\r\nc",
      edited: "a\nb\nc!\nd",
      want: "a\r\nb\r\nc!\r\nd",
      breaks: "\r\n",
    },
    "all LF": { from: "a\nb", edited: "a\nb!", want: "a\nb!", breaks: "\n" },
    "all CR": { from: "a\rb", edited: "a\nb!", want: "a\rb!", breaks: "\r" },
    "one line": { from: "a", edited: "a\nb", want: "a\nb", breaks: "\n" },
    "mixed, edited": { from: "a\r\nb\nc", edited: "a\nb\nc!", want: "a\nb\nc!" },
    "mixed, put back as it was": { from: "a\r\nb\nc", edited: "a\nb\nc", want: "a\r\nb\nc" },
    "never edited": { from: "a\r\nb", edited: "a\r\nb", want: "a\r\nb", breaks: "\r\n" },
  };
  for (const [name, { from, edited, want, breaks }] of Object.entries(cases)) {
    it(name, () => {
      expect(withBreaksOf(from, edited)).toBe(want);
      expect(lineBreak(from)).toBe(breaks);
    });
  }
});
