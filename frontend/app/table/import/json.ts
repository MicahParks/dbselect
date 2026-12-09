export type JsonRecord = Record<string, unknown>;

interface RawJson {
  rawJSON: string;
}

// JSON.parse reads a number into a double, which cannot hold every 64-bit key or long decimal. Where the browser
// has it, the number's own text is kept instead.
const json = JSON as typeof JSON & {
  rawJSON?: (text: string) => RawJson;
  isRawJSON?: (value: unknown) => value is RawJson;
};

function parseObject(text: string): unknown {
  const raw = json.rawJSON;
  if (!raw) {
    return JSON.parse(text);
  }
  const reviver = (_key: string, value: unknown, context?: { source?: string }) =>
    typeof value === "number" && context?.source !== undefined ? raw(context.source) : value;
  return JSON.parse(text, reviver as (key: string, value: unknown) => unknown);
}

/** jsonText is a JSON value as the text of a cell: a string as it is, an object or an array as JSON, null as NULL. */
export function jsonText(value: unknown): string | null {
  if (value === null || value === undefined) {
    return null;
  }
  if (typeof value === "string") {
    return value;
  }
  if (json.isRawJSON?.(value)) {
    return value.rawJSON;
  }
  return typeof value === "object" ? JSON.stringify(value) : String(value);
}

const SPACE = /\s/;

/**
 * JsonParser reads the objects of a JSON file given to it in pieces of any size: the elements of one array, or
 * objects one after another, as a file of an object per line holds them.
 */
export class JsonParser {
  /** held is the part of an object that earlier pieces carried. */
  private held = "";
  private depth = 0;
  private inString = false;
  private escaped = false;
  private opened = false;
  private closed = false;
  private count = 0;

  /** push takes the next text and returns the objects it completed. */
  push(text: string): JsonRecord[] {
    const records: JsonRecord[] = [];
    let from = 0;
    for (let i = 0; i < text.length; i++) {
      const c = text[i]!;
      if (this.depth === 0) {
        if (SPACE.test(c) || c === "﻿") {
          continue;
        }
        if (c === "{" && !this.closed) {
          this.depth = 1;
          from = i;
        } else if (c === "[" && !this.opened && this.count === 0) {
          this.opened = true;
        } else if (c === "]" && this.opened && !this.closed) {
          this.closed = true;
        } else if (!(c === "," && this.opened && !this.closed)) {
          throw new Error(
            `Object ${this.count + 1} is not one: the file must hold an array of objects, or an object per line.`,
          );
        }
        continue;
      }
      if (this.inString) {
        if (this.escaped) {
          this.escaped = false;
        } else if (c === "\\") {
          this.escaped = true;
        } else if (c === '"') {
          this.inString = false;
        }
      } else if (c === '"') {
        this.inString = true;
      } else if (c === "{" || c === "[") {
        this.depth++;
      } else if (c === "}" || c === "]") {
        this.depth--;
        if (this.depth === 0) {
          records.push(this.record(this.held + text.slice(from, i + 1)));
          this.held = "";
        }
      }
    }
    if (this.depth > 0) {
      this.held += text.slice(from);
    }
    return records;
  }

  /** end refuses a file that stops inside an object or its array. */
  end(): void {
    if (this.depth > 0) {
      throw new Error(`The file ends inside object ${this.count + 1}.`);
    }
    if (this.opened && !this.closed) {
      throw new Error("The file's array is not closed.");
    }
  }

  private record(text: string): JsonRecord {
    this.count++;
    try {
      return parseObject(text) as JsonRecord;
    } catch (err) {
      throw new Error(
        `Object ${this.count} is not JSON: ${err instanceof Error ? err.message : String(err)}`,
        { cause: err },
      );
    }
  }
}

/** parseJson reads a file's text as objects, some each time text arrives. */
export async function* parseJson(text: AsyncIterable<string>): AsyncGenerator<JsonRecord[]> {
  const parser = new JsonParser();
  for await (const piece of text) {
    const records = parser.push(piece);
    if (records.length > 0) {
      yield records;
    }
  }
  parser.end();
}
