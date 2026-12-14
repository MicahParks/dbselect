import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { RowSchema, type Row } from "~/gen/dbselect/v1/result_pb";
import { ResultRows, type RowSort } from "./result-rows";

/** row is a row of cells: a string its text, null NULL, undefined a field its document lacks. */
function row(...values: (string | null | undefined)[]): Row {
  return create(RowSchema, {
    cells: values.map((v) =>
      v === undefined ? { absent: true } : v === null ? { isNull: true } : { text: v },
    ),
  });
}

function stored(width: number, ...rows: Row[]): ResultRows {
  const out = new ResultRows(width);
  out.append(rows);
  return out;
}

describe("ResultRows", () => {
  it("keeps each batch's rows after the ones before, in place", () => {
    const rows = new ResultRows(2);
    rows.append([row("a", "1"), row("b", null)]);
    rows.append([row("c", undefined)]);
    expect(rows.length).toBe(3);
    expect(rows.at(0)).toEqual({ __i: 0, c0: "a", c1: "1" });
    expect(rows.at(1)).toEqual({ __i: 1, c0: "b", c1: null });
    expect(rows.at(2)).toEqual({ __i: 2, c0: "c" });
    expect(rows.at(3)).toBeUndefined();
    expect(rows.at(-1)).toBeUndefined();
    expect(rows.value(1, 1)).toBeNull();
    expect(rows.value(2, 1)).toBeUndefined();
  });

  it("holds more rows than one chunk of them", () => {
    const rows = new ResultRows(3);
    for (let batch = 0; batch < 10; batch++) {
      rows.append(
        Array.from({ length: 256 }, (_, i) => row(`${batch * 256 + i}`, "x", `${batch}`)),
      );
    }
    expect(rows.length).toBe(2560);
    for (const i of [0, 1023, 1024, 1025, 2047, 2048, 2559]) {
      expect(rows.at(i)).toEqual({ __i: i, c0: `${i}`, c1: "x", c2: `${Math.floor(i / 256)}` });
    }
  });

  it("gives a page of rows, and what is there of a page past the end", () => {
    const rows = stored(1, row("a"), row("b"), row("c"), row("d"), row("e"));
    expect(rows.page(1, 3).map((r) => r.c0)).toEqual(["b", "c"]);
    expect(rows.page(3, 10).map((r) => r.c0)).toEqual(["d", "e"]);
    expect(rows.page(5, 10)).toEqual([]);
    expect(rows.page(0, 2, Uint32Array.of(4, 3, 2, 1, 0)).map((r) => r.__i)).toEqual([4, 3]);
  });

  it("gives a chart every row's values, a field its document lacks as NULL", () => {
    expect(stored(2, row("a", null), row(undefined, "2")).cells()).toEqual([
      ["a", null],
      [null, "2"],
    ]);
  });

  describe("order", () => {
    const text = stored(1, row("b"), row(null), row("A"), row(undefined), row("a"), row("C"));
    const numbers = stored(
      1,
      row("10"),
      row("9"),
      row(null),
      row("-1.5"),
      row("n/a"),
      row(undefined),
      row("1e3"),
      row("9"),
    );
    const two = stored(2, row("x", "2"), row("y", "1"), row("x", "1"), row("y", "2"));
    const cases: Record<string, { rows: ResultRows; sort: RowSort[]; want: number[] | undefined }> =
      {
        "no sort is the rows as they came": { rows: text, sort: [], want: undefined },
        "text without case, NULL first, ties as they came, a lacking field last": {
          rows: text,
          sort: [{ col: 0, desc: false, numeric: false }],
          want: [1, 2, 4, 0, 5, 3],
        },
        "text descending keeps a lacking field last and ties as they came": {
          rows: text,
          sort: [{ col: 0, desc: true, numeric: false }],
          want: [5, 0, 2, 4, 1, 3],
        },
        "numbers by value, NULL first, text after them": {
          rows: numbers,
          sort: [{ col: 0, desc: false, numeric: true }],
          want: [2, 3, 1, 7, 0, 6, 4, 5],
        },
        "numbers descending": {
          rows: numbers,
          sort: [{ col: 0, desc: true, numeric: true }],
          want: [4, 6, 0, 1, 7, 3, 2, 5],
        },
        "a number column as text sorts by its digits": {
          rows: numbers,
          sort: [{ col: 0, desc: false, numeric: false }],
          want: [2, 3, 0, 6, 1, 7, 4, 5],
        },
        "a second column orders the first's ties": {
          rows: two,
          sort: [
            { col: 0, desc: false, numeric: false },
            { col: 1, desc: true, numeric: true },
          ],
          want: [0, 2, 3, 1],
        },
      };
    for (const [name, tt] of Object.entries(cases)) {
      it(name, () => {
        const got = tt.rows.order(tt.sort);
        expect(got && Array.from(got)).toEqual(tt.want);
      });
    }

    it("sorts again once rows arrive", () => {
      const rows = stored(1, row("b"), row("c"));
      const sort = [{ col: 0, desc: false, numeric: false }];
      const before = rows.order(sort);
      expect(rows.order(sort)).toBe(before);
      rows.append([row("a")]);
      expect(Array.from(rows.order(sort)!)).toEqual([2, 0, 1]);
    });
  });
});
