import { describe, expect, it } from "vitest";

import { JsonParser, jsonText, parseJson, type JsonRecord } from "./json";
import { pieces } from "./pieces";

async function read(text: string, size: number): Promise<Record<string, string | null>[]> {
  const got: JsonRecord[] = [];
  for await (const records of parseJson(pieces(text, size))) {
    got.push(...records);
  }
  return got.map((record) =>
    Object.fromEntries(Object.entries(record).map(([key, value]) => [key, jsonText(value)])),
  );
}

describe("JsonParser", () => {
  const cases: Record<string, { text: string; want: Record<string, string | null>[] }> = {
    "an array of objects": {
      text: '[{"a": 1, "b": "x"}, {"a": 2, "b": null}]',
      want: [
        { a: "1", b: "x" },
        { a: "2", b: null },
      ],
    },
    "an object per line": {
      text: '{"a": 1}\n{"a": 2}\r\n\n{"a": 3}\n',
      want: [{ a: "1" }, { a: "2" }, { a: "3" }],
    },
    "braces, brackets, and quotes inside strings": {
      text: '[{"a": "}]{[ \\" \\\\"}, {"a": "\\\\"}]',
      want: [{ a: '}]{[ " \\' }, { a: "\\" }],
    },
    "nested values are kept as JSON": {
      text: '[{"a": {"b": [1, {"c": true}]}, "d": [], "e": false}]',
      want: [{ a: '{"b":[1,{"c":true}]}', d: "[]", e: "false" }],
    },
    "a number keeps its digits": {
      text: '[{"id": 9007199254740993, "price": 1.10, "nested": {"id": 9007199254740993}}]',
      want: [{ id: "9007199254740993", price: "1.10", nested: '{"id":9007199254740993}' }],
    },
    "an empty array": { text: " [ ] ", want: [] },
    nothing: { text: "", want: [] },
  };
  for (const [name, { text, want }] of Object.entries(cases)) {
    for (const size of [text.length || 1, 7, 1]) {
      it(`${name}, ${size} characters at a time`, async () => {
        expect(await read(text, size)).toEqual(want);
      });
    }
  }

  it("returns each object with the text that completes it", () => {
    const parser = new JsonParser();
    expect(parser.push('[{"a": 1}, {"a"')).toHaveLength(1);
    expect(parser.push(": 2")).toHaveLength(0);
    expect(parser.push("}]")).toHaveLength(1);
    parser.end();
  });

  const refusals: Record<string, { text: string; want: string }> = {
    "an array of something else": { text: "[1, 2]", want: "Object 1 is not one" },
    "a value that is no object or array": { text: '"text"', want: "Object 1 is not one" },
    "an object after the array": { text: '[{"a": 1}] {"a": 2}', want: "Object 2 is not one" },
    "an object that is not JSON": { text: '[{"a": 1}, {a: 2}]', want: "Object 2 is not JSON" },
    "a file that stops inside an object": {
      text: '[{"a": 1}, {"a": ',
      want: "ends inside object 2",
    },
    "an array that is not closed": { text: '[{"a": 1}', want: "array is not closed" },
  };
  for (const [name, { text, want }] of Object.entries(refusals)) {
    it(`refuses ${name}`, async () => {
      await expect(read(text, 3)).rejects.toThrow(want);
    });
  }
});
