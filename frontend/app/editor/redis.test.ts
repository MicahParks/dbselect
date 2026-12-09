import {
  CompletionContext,
  type CompletionResult,
  type CompletionSource,
} from "@codemirror/autocomplete";
import { EditorState } from "@codemirror/state";
import { describe, expect, it, vi } from "vitest";

import { keyAt } from "./redis-commands";
import { keyLookup, keyPattern, quoteArg, redis, spotOf, tokenize, type Keyspace } from "./redis";

function tokens(line: string): [string, string | null][] {
  const out: [string, string | null][] = [];
  tokenize(line, (token, style) => {
    if (token.trim() !== "") {
      out.push([token, style]);
    }
  });
  return out;
}

describe("tokenize", () => {
  const cases: Record<string, { line: string; want: [string, string | null][] }> = {
    "a command and a key": {
      line: "GET user:1",
      want: [
        ["GET", "keyword"],
        ["user:1", null],
      ],
    },
    "a command in lower case, and numbers": {
      line: "zadd board -1.5 a 2e3 b +inf c",
      want: [
        ["zadd", "keyword"],
        ["board", null],
        ["-1.5", "number"],
        ["a", null],
        ["2e3", "number"],
        ["b", null],
        ["+inf", "number"],
        ["c", null],
      ],
    },
    "redis-cli's quoting": {
      line: `SET "a key" 'it\\'s' "say \\"hi\\" \\x41"`,
      want: [
        ["SET", "keyword"],
        ['"a key"', "string"],
        ["'it\\'s'", "string"],
        ['"say \\"hi\\" \\x41"', "string"],
      ],
    },
    "a single quote's backslash escapes only a quote": {
      line: "ECHO 'a\\b' 1",
      want: [
        ["ECHO", "keyword"],
        ["'a\\b'", "string"],
        ["1", "number"],
      ],
    },
    "an unclosed quote runs to the line's end": {
      line: 'SET k "open 1',
      want: [
        ["SET", "keyword"],
        ["k", null],
        ['"open 1', "string"],
      ],
    },
    "a known subcommand": {
      line: "config get maxmemory",
      want: [
        ["config", "keyword"],
        ["get", "keyword"],
        ["maxmemory", null],
      ],
    },
    "an unknown subcommand": {
      line: "CLIENT NOPE 1",
      want: [
        ["CLIENT", "keyword"],
        ["NOPE", null],
        ["1", "number"],
      ],
    },
    "a second word that is no container's": {
      line: "GET LIST",
      want: [
        ["GET", "keyword"],
        ["LIST", null],
      ],
    },
    "a comment line": {
      line: "  # GET x",
      want: [["# GET x", "lineComment"]],
    },
    "a # inside a command": {
      line: "GET #tag",
      want: [
        ["GET", "keyword"],
        ["#tag", null],
      ],
    },
  };
  for (const [name, c] of Object.entries(cases)) {
    it(name, () => {
      expect(tokens(c.line)).toEqual(c.want);
    });
  }

  it("counts a word of a bare and a quoted part once", () => {
    expect(spotOf('SET a"b c" ')).toMatchObject({ index: 2, typed: "" });
  });
});

describe("spotOf", () => {
  const cases: Record<string, { before: string; want: Record<string, unknown> | null }> = {
    "an empty line": { before: "", want: { index: 0, from: 0, typed: "" } },
    "the command typed": { before: "  ge", want: { index: 0, from: 2, typed: "ge" } },
    "a key typed": { before: "get us", want: { index: 1, from: 4, typed: "us", command: "GET" } },
    "after a container": {
      before: "OBJECT encoding ",
      want: { index: 2, from: 16, typed: "", command: "OBJECT", sub: "ENCODING" },
    },
    "inside a quote": { before: 'SET "a b', want: { index: 1, from: 4, typed: '"a b' } },
    "a comment": { before: "# GET ", want: null },
  };
  for (const [name, c] of Object.entries(cases)) {
    it(name, () => {
      const spot = spotOf(c.before);
      if (c.want === null) {
        expect(spot).toBeNull();
      } else {
        expect(spot).toMatchObject(c.want);
      }
    });
  }
});

describe("keyAt", () => {
  const cases: Record<string, { words: [string, string]; index: number; want: boolean }> = {
    "GET's key": { words: ["GET", "K"], index: 1, want: true },
    "SET's value": { words: ["SET", "K"], index: 2, want: false },
    "DEL's every argument": { words: ["DEL", "A"], index: 3, want: true },
    "MSET's keys": { words: ["MSET", "A"], index: 3, want: true },
    "MSET's values": { words: ["MSET", "A"], index: 2, want: false },
    "OBJECT ENCODING's key": { words: ["OBJECT", "ENCODING"], index: 2, want: true },
    "CONFIG GET's parameter": { words: ["CONFIG", "GET"], index: 2, want: false },
    "PING's message": { words: ["PING", "HI"], index: 1, want: false },
    "a module's command": { words: ["TS.ADD", "K"], index: 1, want: true },
  };
  for (const [name, c] of Object.entries(cases)) {
    it(name, () => {
      expect(keyAt(c.words[0], c.words[1], c.index)).toBe(c.want);
    });
  }
});

describe("keyPattern", () => {
  const cases: Record<string, { prefix: string; want: string }> = {
    "nothing typed": { prefix: "", want: "*" },
    "a plain prefix": { prefix: "user:", want: "user:*" },
    "glob characters escaped": { prefix: "a*b?c[d]e\\f", want: "a\\*b\\?c\\[d\\]e\\\\f*" },
  };
  for (const [name, c] of Object.entries(cases)) {
    it(name, () => {
      expect(keyPattern(c.prefix)).toBe(c.want);
    });
  }
});

describe("quoteArg", () => {
  const cases: Record<string, { arg: string; want: string }> = {
    "a bare word": { arg: "user:1", want: "user:1" },
    "white space": { arg: "a key", want: '"a key"' },
    "quotes and a backslash": { arg: `it's "x" \\`, want: `"it's \\"x\\" \\\\"` },
    "control characters": { arg: "a\nb\x01", want: '"a\\nb\\x01"' },
    "text past ASCII": { arg: "café", want: '"café"' },
    nothing: { arg: "", want: '""' },
  };
  for (const [name, c] of Object.entries(cases)) {
    it(name, () => {
      expect(quoteArg(c.arg)).toBe(c.want);
    });
  }
});

describe("keyLookup", () => {
  it("waits for a pause, then runs one request at a time", async () => {
    vi.useFakeTimers();
    try {
      const asked: string[] = [];
      let finish = () => {};
      const find = vi.fn(
        (pattern: string) =>
          new Promise<{ key: string; type: string }[]>((resolve) => {
            asked.push(pattern);
            finish = () => resolve([{ key: pattern, type: "string" }]);
          }),
      );
      const keys = keyLookup(find, 100);
      const first = keys("a", new AbortController().signal);
      await vi.advanceTimersByTimeAsync(100);
      const second = keys("ab", new AbortController().signal);
      const dropped = new AbortController();
      const third = keys("abc", dropped.signal);
      dropped.abort();
      await vi.advanceTimersByTimeAsync(100);
      expect(asked).toEqual(["a*"]);
      finish();
      expect(await first).toEqual([{ key: "a*", type: "string" }]);
      await vi.advanceTimersByTimeAsync(0);
      expect(asked).toEqual(["a*", "ab*"]);
      finish();
      expect(await second).toEqual([{ key: "ab*", type: "string" }]);
      expect(await third).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("completion", () => {
  const keyspace: Keyspace = {
    databases: ["0", "1", "2", "10", "11"],
    keys: vi.fn(async (prefix: string) => [
      { key: `${prefix}1`, type: "string" },
      { key: `${prefix} 2`, type: "hash" },
    ]),
  };

  async function complete(doc: string, explicit = false): Promise<CompletionResult | null> {
    const state = EditorState.create({ doc, extensions: redis(keyspace) });
    const [source] = state.languageDataAt<CompletionSource>("autocomplete", doc.length);
    return (await source!(new CompletionContext(state, doc.length, explicit))) ?? null;
  }

  it("offers commands at a line's start, in upper case with their summaries", async () => {
    const result = await complete("hge");
    expect(result?.from).toBe(0);
    expect(result?.options).toContainEqual({
      label: "HGETALL",
      detail: "Returns every field and value of a hash",
      type: "keyword",
    });
    expect(result?.options.map((o) => o.label)).toContain("CLIENT LIST");
  });

  it("offers a container's subcommands", async () => {
    const result = await complete("CLIENT l");
    expect(result?.from).toBe(7);
    expect(result?.options.map((o) => o.label)).toContain("LIST");
    expect(result?.options.map((o) => o.label)).not.toContain("CLIENT LIST");
  });

  it("offers the databases a prefix begins after SELECT, in the server's order", async () => {
    const labels = async (doc: string, explicit = false) => {
      const result = await complete(doc, explicit);
      expect(result?.filter).toBe(false);
      return result?.options.map((o) => o.label);
    };
    expect(await labels("SELECT ", true)).toEqual(["0", "1", "2", "10", "11"]);
    expect(await labels("SELECT 1")).toEqual(["1", "10", "11"]);
  });

  it("offers keys where a command takes one, quoted where they must be", async () => {
    const result = await complete("GET user:");
    expect(result?.from).toBe(4);
    expect(result?.options).toEqual([
      { label: "user:1", apply: "user:1", detail: "string", type: "variable" },
      { label: "user: 2", apply: '"user: 2"', detail: "hash", type: "variable" },
    ]);
  });

  it("offers no key where a command takes none, nor before anything is typed", async () => {
    expect(await complete("SET k v")).toBeNull();
    expect(await complete("GET ")).toBeNull();
    expect(await complete("# GET u")).toBeNull();
  });
});
