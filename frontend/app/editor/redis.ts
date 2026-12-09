import type { Completion, CompletionContext, CompletionResult } from "@codemirror/autocomplete";
import { StreamLanguage, StringStream, type StreamParser } from "@codemirror/language";
import type { Extension } from "@codemirror/state";

import { matchLiteral } from "~/lib/syntax";
import { commands, isSubcommand, keyAt, subcommands, type RedisCommand } from "./redis-commands";

/** redisDialect is the editor dialect an engine's traits name for Redis's commands, Valkey's too. */
export const redisDialect = "Redis";

/** keyLimit is the most keys a lookup asks for. */
export const keyLimit = 50;

/** KeyHit is a key a lookup found, with its type. */
export interface KeyHit {
  key: string;
  type: string;
}

/** Keyspace is what completion asks of the connection: its logical databases, and the keys a prefix begins. */
export interface Keyspace {
  /** databases are the logical databases' numbers, which SELECT takes. */
  databases: string[];
  /** keys are at most keyLimit keys beginning with prefix, or null when the lookup was aborted or failed. */
  keys: (prefix: string, signal: AbortSignal) => Promise<KeyHit[] | null>;
}

/** Line is what the tokenizer has read of a line: the word it is in, where that began, and the first two words. */
interface Line {
  /** word is the index of the last token's word, -1 before the first. */
  word: number;
  /** open is a word that goes on into the next token: nothing has ended it yet. */
  open: boolean;
  from: number;
  /** command and sub are the first and second words in upper case. */
  command: string;
  sub: string;
  comment: boolean;
}

const startLine = (): Line => ({
  word: -1,
  open: false,
  from: 0,
  command: "",
  sub: "",
  comment: false,
});

const number = /^[-+]?(\d+\.?\d*|\.\d+)(e[-+]?\d+)?$|^[-+]?inf$/i;

/**
 * quoted reads a quoted part to its closing quote, or the line's end: in double quotes a backslash escapes any
 * character, in single quotes only a quote.
 */
function quoted(stream: StringStream, quote: string): void {
  for (let c = stream.next(); c; c = stream.next()) {
    if (c === quote) {
      return;
    }
    if (c === "\\" && (quote === '"' || stream.peek() === "'")) {
      stream.next();
    }
  }
}

/**
 * redisParser reads a line as redis-cli does: words parted by white space, each bare or quoted. The first is the
 * command and a container's known subcommand after it is too, both keywords; a line whose first word begins with #
 * is a comment.
 */
const redisParser: StreamParser<Line> = {
  name: "redis",
  startState: startLine,
  token(stream, line) {
    if (stream.sol()) {
      Object.assign(line, startLine());
    }
    if (stream.eatSpace()) {
      line.open = false;
      return null;
    }
    const begins = !line.open;
    if (begins) {
      line.word++;
      line.from = stream.pos;
      line.open = true;
    }
    if (begins && line.word === 0 && stream.peek() === "#") {
      stream.skipToEnd();
      line.comment = true;
      return "lineComment";
    }
    const first = stream.next();
    if (first === '"' || first === "'") {
      quoted(stream, first);
      return "string";
    }
    stream.eatWhile(/[^\s"']/);
    const word = stream.current().toUpperCase();
    if (line.word === 0) {
      line.command = word;
      return "keyword";
    }
    if (line.word === 1) {
      line.sub = word;
      if (isSubcommand(line.command, word)) {
        return "keyword";
      }
    }
    return number.test(word) ? "number" : null;
  },
  languageData: { commentTokens: { line: "#" } },
};

/** tokenize reads text as one line, handing each token and its style to each, and returns what it read. */
export function tokenize(
  text: string,
  each?: (token: string, style: string | null) => void,
): Readonly<Line> {
  const line = startLine();
  const stream = new StringStream(text, 4, 2);
  while (!stream.eol()) {
    stream.start = stream.pos;
    const style = redisParser.token(stream, line);
    each?.(stream.current(), style);
  }
  return line;
}

/** Spot is the word a cursor is in: its index, where it begins, what is typed of it, and the command's words. */
interface Spot {
  index: number;
  from: number;
  typed: string;
  command: string;
  sub: string;
}

/** spotOf is the word at the end of before, the line's text up to the cursor, or null in a comment. */
export function spotOf(before: string): Spot | null {
  const line = tokenize(before);
  if (line.comment) {
    return null;
  }
  const { command, sub } = line;
  return line.open
    ? { index: line.word, from: line.from, typed: before.slice(line.from), command, sub }
    : { index: line.word + 1, from: before.length, typed: "", command, sub };
}

/** keyPattern is a SCAN MATCH pattern of the keys that begin with prefix. */
export function keyPattern(prefix: string): string {
  return `${matchLiteral(prefix)}*`;
}

/** quoteArg is an argument as redis-cli reads it back: bare where it can be, else double-quoted with its escapes. */
export function quoteArg(arg: string): string {
  if (/^[\x21-\x7e]+$/.test(arg) && !/["'\\]/.test(arg)) {
    return arg;
  }
  const escapes: Record<string, string> = {
    "\\": "\\\\",
    '"': '\\"',
    "\n": "\\n",
    "\r": "\\r",
    "\t": "\\t",
    "\x07": "\\a",
    "\b": "\\b",
  };
  const body = arg.replace(
    /[\\"\n\r\t\x07\b]|[\x00-\x1f\x7f]/g,
    (c) => escapes[c] ?? `\\x${c.charCodeAt(0).toString(16).padStart(2, "0")}`,
  );
  return `"${body}"`;
}

function wait(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const timer = setTimeout(resolve, ms);
    signal.addEventListener(
      "abort",
      () => {
        clearTimeout(timer);
        resolve();
      },
      { once: true },
    );
  });
}

/**
 * keyLookup asks find for the keys a prefix begins once typing pauses, one request at a time: a lookup waits for
 * the one in flight, and one aborted meanwhile asks nothing.
 */
export function keyLookup(
  find: (pattern: string, signal: AbortSignal) => Promise<KeyHit[]>,
  pause = 250,
): Keyspace["keys"] {
  let flight: Promise<unknown> = Promise.resolve();
  return async (prefix, signal) => {
    await wait(pause, signal);
    for (let ahead = flight; !signal.aborted; ahead = flight) {
      await ahead;
      if (ahead === flight) {
        break;
      }
    }
    if (signal.aborted) {
      return null;
    }
    const asked = find(keyPattern(prefix), signal);
    flight = asked.catch(() => undefined);
    return asked.catch(() => null);
  };
}

const bare = /^[^\s"']*$/;

const option = (c: RedisCommand, label = c.name): Completion => ({
  label,
  detail: c.summary,
  type: "keyword",
});

const commandOptions = commands.map((c) => option(c));

const subcommandOptions = new Map(
  [...subcommands].map(([container, subs]) => [
    container,
    subs.map((c) => option(c, c.name.slice(container.length + 1))),
  ]),
);

/**
 * completeRedis offers command names at a line's start, a container's subcommands after it, the databases the typed
 * prefix begins after SELECT, in the server's order, and, where a command takes a key, the keys the prefix begins.
 */
function completeRedis(keyspace: Keyspace | undefined) {
  return async (context: CompletionContext): Promise<CompletionResult | null> => {
    const line = context.state.doc.lineAt(context.pos);
    const spot = spotOf(line.text.slice(0, context.pos - line.from));
    if (!spot || (spot.typed === "" && !context.explicit)) {
      return null;
    }
    const from = line.from + spot.from;
    const offer = (options: Completion[]) => ({ from, options, validFor: bare });
    if (spot.index === 0) {
      return offer(commandOptions);
    }
    const subs = subcommandOptions.get(spot.command);
    if (spot.index === 1 && subs) {
      return offer(subs);
    }
    if (spot.index === 1 && spot.command === "SELECT") {
      const databases = keyspace?.databases.filter((d) => d.startsWith(spot.typed)) ?? [];
      return {
        from,
        options: databases.map((label) => ({ label, type: "constant" })),
        filter: false,
      };
    }
    if (!keyspace || !bare.test(spot.typed) || !keyAt(spot.command, spot.sub, spot.index)) {
      return null;
    }
    const aborted = new AbortController();
    context.addEventListener("abort", () => aborted.abort(), { onDocChange: true });
    const hits = await keyspace.keys(spot.typed, aborted.signal);
    if (!hits) {
      return null;
    }
    const typed = spot.typed;
    return {
      from,
      options: hits.map((h) => ({
        label: h.key,
        apply: quoteArg(h.key),
        detail: h.type,
        type: "variable",
      })),
      // Every key the prefix begins came back: typing on narrows them here, with no lookup.
      validFor:
        hits.length < keyLimit
          ? (text: string) => text.startsWith(typed) && bare.test(text)
          : undefined,
    };
  };
}

const redisLanguage = StreamLanguage.define(redisParser);

/** redis is the editor's language for Redis's commands, completing from keyspace where it is given. */
export function redis(keyspace?: Keyspace): Extension {
  return [redisLanguage, redisLanguage.data.of({ autocomplete: completeRedis(keyspace) })];
}
