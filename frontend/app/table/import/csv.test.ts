import { readFileSync } from "node:fs";
import { join } from "node:path";

import { describe, expect, it } from "vitest";

import { CsvParser, detectDelimiter, parseCsv, type Field } from "./csv";
import { pieces } from "./pieces";

function whole(text: string, delimiter = ",", header = true): Field[][] {
  const parser = new CsvParser(delimiter, header);
  return [...parser.push(text), ...parser.end()];
}

describe("CsvParser", () => {
  const cases: Record<string, { text: string; delimiter?: string; want: Field[][] }> = {
    "rows and fields": { text: "a,b\n1,2\n", want: [["a", "b"], ["1", "2"]] }, // prettier-ignore
    "a last row without a line ending": { text: "a,b\n1,2", want: [["a", "b"], ["1", "2"]] }, // prettier-ignore
    "CRLF, a lone CR, and LF end a row": {
      text: "a\r\nb\rc\nd",
      want: [["a"], ["b"], ["c"], ["d"]],
    },
    "blank lines are no rows": { text: "\na,b\n\n\r\nc,d\n\n", want: [["a", "b"], ["c", "d"]] }, // prettier-ignore
    "a blank line under one column's header is a row of no value": {
      text: "\nname\nAnn\n\nBob\r\n\r\n",
      want: [["name"], ["Ann"], [null], ["Bob"], [null]],
    },
    "an empty field is null, a quoted empty one a string": {
      text: 'a,,""\n,\n',
      want: [["a", null, ""], [null, null]], // prettier-ignore
    },
    "a line of one quoted empty field is a row": { text: '""\n', want: [[""]] },
    "quotes hold delimiters, line endings, and doubled quotes": {
      text: '"a,b","line 1\r\nline 2","say ""hi"""\n',
      want: [["a,b", "line 1\r\nline 2", 'say "hi"']],
    },
    "a quote inside an unquoted field is a character": {
      text: 'a 5" pipe,b"c\n',
      want: [['a 5" pipe', 'b"c']],
    },
    "text after a closing quote joins the field": { text: '"a"b,c\n', want: [["ab", "c"]] },
    "another delimiter": { text: "a;b,c;\"d;e\"\n", delimiter: ";", want: [["a", "b,c", "d;e"]] }, // prettier-ignore
    tabs: { text: "a\tb c\n", delimiter: "\t", want: [["a", "b c"]] },
    "a trailing delimiter is a last empty field": { text: "a,b,\n", want: [["a", "b", null]] },
    nothing: { text: "", want: [] },
  };
  for (const [name, { text, delimiter, want }] of Object.entries(cases)) {
    it(name, () => {
      expect(whole(text, delimiter)).toEqual(want);
    });
    it(`${name}, a character at a time`, async () => {
      const got: Field[][] = [];
      for await (const rows of parseCsv(pieces(text, 1), delimiter ?? ",")) {
        got.push(...rows);
      }
      expect(got).toEqual(want);
    });
  }

  // The rows a file opened as a table is read as, which an import of it reads the same.
  const shared = JSON.parse(
    readFileSync(
      join(import.meta.dirname, "../../../../internal/csvfile/testdata/import.json"),
      "utf8",
    ),
  ) as { name: string; text: string; delimiter: string; rows: Field[][] }[];
  for (const { name, text, delimiter, rows } of shared) {
    it(`as a file opened: ${name}`, () => {
      expect(whole(text, delimiter, false)).toEqual(rows);
    });
  }

  it("returns each row with the text that completes it", () => {
    const parser = new CsvParser(",");
    expect(parser.push("a,b\n1,")).toEqual([["a", "b"]]);
    expect(parser.push('"2')).toEqual([]);
    expect(parser.push('"\n3')).toEqual([["1", "2"]]);
    expect(parser.end()).toEqual([["3"]]);
  });

  it("refuses a file that ends inside a quoted value", () => {
    const parser = new CsvParser(",");
    parser.push('a,"b');
    expect(() => parser.end()).toThrow("The file ends inside a quoted value.");
  });
});

describe("detectDelimiter", () => {
  const cases: Record<string, { sample: string; want: string }> = {
    commas: { sample: "a,b,c\n1,2,3\n", want: "," },
    "semicolons, with commas in the values": { sample: "a;b\n1,5;2,5\n", want: ";" },
    tabs: { sample: "a\tb\n1\t2\n", want: "\t" },
    pipes: { sample: "a|b|c\n1|2|3\n", want: "|" },
    "one column": { sample: "a\n1\n", want: "," },
    "a delimiter that splits the rows unevenly loses": {
      sample: "a;b\n1,2,3;4\n5;6\n",
      want: ";",
    },
    "a delimiter inside quotes does not count": { sample: '"a;b",c\n"1;2",3\n', want: "," },
    nothing: { sample: "", want: "," },
  };
  for (const [name, { sample, want }] of Object.entries(cases)) {
    it(name, () => {
      expect(detectDelimiter(sample)).toBe(want);
    });
  }
});
