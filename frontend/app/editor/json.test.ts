import { describe, expect, it } from "vitest";

import { checkJson, errorText, formatJson, looksLikeJson, type JsonLayout } from "./json";

describe("formatJson", () => {
  const cases: Record<string, { layout: JsonLayout; text: string; want: string }> = {
    "keeps a 64-bit number, a decimal's zeros, and an exponent as typed": {
      layout: "format",
      text: '{"id":9007199254740993,"price":1.10,"big":1E400,"neg":-0}',
      want: [
        "{",
        '  "id": 9007199254740993,',
        '  "price": 1.10,',
        '  "big": 1E400,',
        '  "neg": -0',
        "}",
      ].join("\n"),
    },
    "keeps the keys' order and a repeated key, which JSON.parse would sort and drop": {
      layout: "format",
      text: '{"2":"b","1":"a","1":"c"}',
      want: ["{", '  "2": "b",', '  "1": "a",', '  "1": "c"', "}"].join("\n"),
    },
    "indents by depth and leaves an empty object and array on one line": {
      layout: "format",
      text: '{"a":{},"b":[],"c":[{"d":[1,2]},[ ]]}',
      want: [
        "{",
        '  "a": {},',
        '  "b": [],',
        '  "c": [',
        "    {",
        '      "d": [',
        "        1,",
        "        2",
        "      ]",
        "    },",
        "    []",
        "  ]",
        "}",
      ].join("\n"),
    },
    "leaves a string's own white space and escapes alone": {
      layout: "format",
      text: '[" a  b ","\\u00e9\\n\\"{}[],:"]',
      want: ["[", '  " a  b ",', '  "\\u00e9\\n\\"{}[],:"', "]"].join("\n"),
    },
    "compacts to no white space outside a string": {
      layout: "compact",
      text: '{\n  "a b" : [ 1 ,\t" x " , null ] ,\r\n  "c" : { }\n}',
      want: '{"a b":[1," x ",null],"c":{}}',
    },
    "lays out a value that is no object or array": {
      layout: "format",
      text: '  "alone"\n',
      want: '"alone"',
    },
    "formats what was formatted to the same text": {
      layout: "format",
      text: ["{", '  "a": [', "    true", "  ]", "}"].join("\n"),
      want: ["{", '  "a": [', "    true", "  ]", "}"].join("\n"),
    },
    "returns text that is not JSON as it is": {
      layout: "format",
      text: '{"a": 1,}',
      want: '{"a": 1,}',
    },
  };
  for (const [name, c] of Object.entries(cases)) {
    it(name, () => {
      expect(formatJson(c.text, c.layout)).toBe(c.want);
    });
  }
});

describe("checkJson", () => {
  const valid: Record<string, string> = {
    "an object of every kind of value":
      '{"s":"x","n":-1.5e-3,"t":true,"f":false,"z":null,"o":{},"a":[]}',
    "white space of all four kinds around tokens": " \t\r\n[ 1 ,\n2 ]\n",
    "a number alone": "0",
    "a string with every escape": '"\\"\\\\\\/\\b\\f\\n\\r\\t\\u12aB"',
    nesting: '[[[{"a":[{"b":{}}]}]]]',
  };
  for (const [name, text] of Object.entries(valid)) {
    it(`takes ${name}`, () => {
      expect(checkJson(text)).toBeNull();
    });
  }

  const cases: Record<string, { text: string; message: string; from: number; to: number }> = {
    "an empty text": { text: "", message: "Expected a value.", from: 0, to: 0 },
    "white space alone": { text: " \n ", message: "Expected a value.", from: 3, to: 3 },
    "a comma before an object's end": {
      text: '{"a":1,}',
      message: "Expected a key in double quotes.",
      from: 7,
      to: 8,
    },
    "a comma before an array's end": {
      text: "[1,]",
      message: "Expected a value.",
      from: 3,
      to: 4,
    },
    "a key without quotes": {
      text: "{key:1}",
      message: 'Expected a key in double quotes or "}".',
      from: 1,
      to: 4,
    },
    "a number as a key": {
      text: '{"a":1,2:3}',
      message: "Expected a key in double quotes.",
      from: 7,
      to: 8,
    },
    "a key without its colon": {
      text: '{"a" 1}',
      message: 'Expected ":" after the key.',
      from: 5,
      to: 6,
    },
    "two elements without a comma": {
      text: "[1 2]",
      message: 'Expected "," or "]".',
      from: 3,
      to: 4,
    },
    "an object closed as an array": {
      text: '{"a":1]',
      message: 'Expected "," or "}".',
      from: 6,
      to: 7,
    },
    "an object that never ends": {
      text: '{"a":1',
      message: 'Expected "," or "}".',
      from: 6,
      to: 6,
    },
    "an array that never starts its first element": {
      text: "[",
      message: 'Expected a value or "]".',
      from: 1,
      to: 1,
    },
    "a second value": {
      text: "{} {}",
      message: "Expected nothing after the value.",
      from: 3,
      to: 4,
    },
    "a closing bracket alone": { text: "]", message: "Expected a value.", from: 0, to: 1 },
    "a word that is no literal": {
      text: '{"a":nul}',
      message: "Expected a value.",
      from: 5,
      to: 8,
    },
    "a literal in upper case": { text: "True", message: "Expected a value.", from: 0, to: 4 },
    "a string that is not closed": {
      text: '["abc',
      message: "The string is not closed.",
      from: 1,
      to: 5,
    },
    "a line break inside a string": {
      text: '"a\nb"',
      message: "A control character in a string must be escaped, a line break as \\n.",
      from: 2,
      to: 3,
    },
    "an escape JSON does not have": {
      text: '"a\\x41"',
      message: "\\x is not an escape.",
      from: 2,
      to: 4,
    },
    "a short unicode escape": {
      text: '"\\u12"',
      message: "\\u takes four hex digits.",
      from: 1,
      to: 6,
    },
    "a string in single quotes": {
      text: "['a']",
      message: "A string takes double quotes.",
      from: 1,
      to: 2,
    },
    "a number with a leading zero": {
      text: "[01]",
      message: "01 is not a number.",
      from: 1,
      to: 3,
    },
    "a number that ends at its point": {
      text: "1.",
      message: "1. is not a number.",
      from: 0,
      to: 2,
    },
    "a minus sign alone": { text: "-", message: "- is not a number.", from: 0, to: 1 },
    "a character JSON has no use for": {
      text: "[\u{1F600}]",
      message: 'Expected a value or "]".',
      from: 1,
      to: 3,
    },
  };
  for (const [name, c] of Object.entries(cases)) {
    it(`refuses ${name}`, () => {
      expect(checkJson(c.text)).toEqual({ message: c.message, from: c.from, to: c.to });
    });
  }
});

describe("looksLikeJson", () => {
  const cases: Record<string, { text: string; want: boolean }> = {
    "an object": { text: '{"a":1}', want: true },
    "an array after white space": { text: "\n [1, 2]", want: true },
    "a string, which any text column holds": { text: '"x"', want: false },
    "a number": { text: "42", want: false },
    "an object that does not parse": { text: "{a}", want: false },
    "text that starts with a bracket": { text: "[draft] call back", want: false },
    "an empty text": { text: "", want: false },
  };
  for (const [name, c] of Object.entries(cases)) {
    it(name, () => {
      expect(looksLikeJson(c.text)).toBe(c.want);
    });
  }
});

describe("errorText", () => {
  const cases: Record<string, { text: string; want: string }> = {
    "an error on the first line": {
      text: "[1 2]",
      want: 'Line 1, column 4: Expected "," or "]".',
    },
    "an error on a later line": {
      text: '{\n  "a": 1,\n  b\n}',
      want: "Line 3, column 3: Expected a key in double quotes.",
    },
    "an error at the end": {
      text: '{\n  "a": 1\n',
      want: 'Line 3, column 1: Expected "," or "}".',
    },
  };
  for (const [name, c] of Object.entries(cases)) {
    it(name, () => {
      const error = checkJson(c.text);
      expect(error).not.toBeNull();
      expect(errorText(c.text, error!)).toBe(c.want);
    });
  }
});
