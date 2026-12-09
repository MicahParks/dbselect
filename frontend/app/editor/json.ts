/** JsonError is where a text stops being JSON, in UTF-16 units, and why. */
export interface JsonError {
  message: string;
  from: number;
  to: number;
}

/** JsonLayout is how a value is laid out: a line per element, indented by two spaces, or no white space at all. */
export type JsonLayout = "format" | "compact";

type Kind = "{" | "}" | "[" | "]" | ":" | "," | "string" | "scalar" | "other";

interface Token {
  kind: Kind;
  from: number;
  to: number;
}

/** Want is what the grammar takes next: first is a container's first element or its end, next a comma or its end. */
type Want = "value" | "first" | "key" | "colon" | "next" | "end";

const PUNCTUATION = "{}[]:,";
const ESCAPES = '"\\/bfnrt';
const HEX4 = /^[0-9a-fA-F]{4}$/;
const NUMBER = /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/;
const NUMBER_RUN = /[-+.\w]+/y;
const WORD_RUN = /[\w$]+/y;
const OPENS = /^[ \t\n\r]*[[{]/;

function isSpace(code: number): boolean {
  return code === 0x20 || code === 0x09 || code === 0x0a || code === 0x0d;
}

/** run is where pattern's match at an offset ends, or the end of the one character there when it matches none. */
function run(pattern: RegExp, text: string, at: number): number {
  pattern.lastIndex = at;
  return pattern.test(text) ? pattern.lastIndex : at + (text.codePointAt(at)! > 0xffff ? 2 : 1);
}

function lexString(text: string, at: number): Token | JsonError {
  for (let i = at + 1; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if (code === 0x22) {
      return { kind: "string", from: at, to: i + 1 };
    }
    if (code < 0x20) {
      return {
        message: "A control character in a string must be escaped, a line break as \\n.",
        from: i,
        to: i + 1,
      };
    }
    if (code !== 0x5c) {
      continue;
    }
    const escape = text[i + 1];
    if (escape === "u") {
      if (!HEX4.test(text.slice(i + 2, i + 6))) {
        return {
          message: "\\u takes four hex digits.",
          from: i,
          to: Math.min(i + 6, text.length),
        };
      }
      i += 5;
    } else if (escape !== undefined && ESCAPES.includes(escape)) {
      i++;
    } else {
      return {
        message: `\\${escape ?? ""} is not an escape.`,
        from: i,
        to: Math.min(i + 2, text.length),
      };
    }
  }
  return { message: "The string is not closed.", from: at, to: text.length };
}

function lex(text: string, at: number): Token | JsonError {
  const c = text[at]!;
  if (PUNCTUATION.includes(c)) {
    return { kind: c as Kind, from: at, to: at + 1 };
  }
  if (c === '"') {
    return lexString(text, at);
  }
  if (c === "'") {
    return { message: "A string takes double quotes.", from: at, to: at + 1 };
  }
  if (c === "-" || (c >= "0" && c <= "9")) {
    const to = run(NUMBER_RUN, text, at);
    const digits = text.slice(at, to);
    return NUMBER.test(digits)
      ? { kind: "scalar", from: at, to }
      : { message: `${digits} is not a number.`, from: at, to };
  }
  const to = run(WORD_RUN, text, at);
  const word = text.slice(at, to);
  const literal = word === "true" || word === "false" || word === "null";
  return { kind: literal ? "scalar" : "other", from: at, to };
}

function expected(want: Want, inside: "{" | "[" | undefined): string {
  switch (want) {
    case "value":
      return "Expected a value.";
    case "first":
      return inside === "{"
        ? 'Expected a key in double quotes or "}".'
        : 'Expected a value or "]".';
    case "key":
      return "Expected a key in double quotes.";
    case "colon":
      return 'Expected ":" after the key.';
    case "next":
      return inside === "{" ? 'Expected "," or "}".' : 'Expected "," or "]".';
    case "end":
      return "Expected nothing after the value.";
  }
}

/** scan reads text as one JSON value (RFC 8259), handing each token to emit, and stops at the first fault. */
function scan(text: string, emit?: (token: Token) => void): JsonError | null {
  const inside: ("{" | "[")[] = [];
  let want: Want = "value";
  let at = 0;
  for (;;) {
    while (at < text.length && isSpace(text.charCodeAt(at))) {
      at++;
    }
    const top = inside.at(-1);
    if (at >= text.length) {
      return want === "end" ? null : { message: expected(want, top), from: at, to: at };
    }
    const token = lex(text, at);
    if ("message" in token) {
      return token;
    }
    const { kind } = token;
    const value = kind === "string" || kind === "scalar" || kind === "{" || kind === "[";
    const closes = top !== undefined && kind === (top === "{" ? "}" : "]");
    const key = want === "key" || (want === "first" && top === "{");
    const taken: Record<Want, boolean> = {
      value,
      first: closes || (key ? kind === "string" : value),
      key: kind === "string",
      colon: kind === ":",
      next: closes || kind === ",",
      end: false,
    };
    if (!taken[want]) {
      return { message: expected(want, top), from: token.from, to: token.to };
    }
    if (kind === "{" || kind === "[") {
      inside.push(kind);
      want = "first";
    } else if (kind === ",") {
      want = top === "{" ? "key" : "value";
    } else if (kind === ":") {
      want = "value";
    } else if (key && !closes) {
      want = "colon";
    } else {
      if (closes) {
        inside.pop();
      }
      want = inside.length > 0 ? "next" : "end";
    }
    emit?.(token);
    at = token.to;
  }
}

/** checkJson is why text is not JSON and where, or null when it is. */
export function checkJson(text: string): JsonError | null {
  return scan(text);
}

/** looksLikeJson reports whether text is a JSON object or array: what a text column holds when it holds JSON. */
export function looksLikeJson(text: string): boolean {
  return OPENS.test(text) && scan(text) === null;
}

/**
 * formatJson lays a JSON value out again and moves nothing but the white space between its tokens: a number keeps its
 * digits, the keys their order, and a repeated key stays, none of which JSON.parse promises. Text that is not JSON
 * is returned as it is.
 */
export function formatJson(text: string, layout: JsonLayout): string {
  const tokens: Token[] = [];
  if (scan(text, (token) => tokens.push(token)) !== null) {
    return text;
  }
  const out: string[] = [];
  let depth = 0;
  const line = () => (layout === "format" ? "\n" + "  ".repeat(depth) : "");
  tokens.forEach((token, n) => {
    const piece = text.slice(token.from, token.to);
    switch (token.kind) {
      case "{":
      case "[": {
        const next = tokens[n + 1]!.kind;
        out.push(piece);
        if (next !== "}" && next !== "]") {
          depth++;
          out.push(line());
        }
        break;
      }
      case "}":
      case "]": {
        const before = tokens[n - 1]!.kind;
        if (before !== "{" && before !== "[") {
          depth--;
          out.push(line());
        }
        out.push(piece);
        break;
      }
      case ",":
        out.push(piece, line());
        break;
      case ":":
        out.push(layout === "format" ? ": " : ":");
        break;
      default:
        out.push(piece);
    }
  });
  return out.join("");
}

/** errorText names an error's line and column in text, both from 1, before its message. */
export function errorText(text: string, error: JsonError): string {
  const before = text.slice(0, error.from);
  const line = before.split("\n").length;
  const column = error.from - before.lastIndexOf("\n");
  return `Line ${line}, column ${column}: ${error.message}`;
}
