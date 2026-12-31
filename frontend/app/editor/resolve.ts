import type { Token } from "./tokens";

/** Name is a name as a statement writes it, and what it says once its quotes are off. */
export interface Name {
  text: string;
  quoted: boolean;
  /** written is the name with the quotes it has in the statement. */
  written: string;
}

/** Source is one entry of a statement's tables: a table, or what stands where one could. */
export interface Source {
  /** table is set where the entry is a table's own name, and not a subquery, a WITH's name, or a function. */
  table?: { schema?: Name; name: Name };
  /** handle is what the statement calls it by: its alias, else its own name. */
  handle?: Name;
  /** aliased is a handle that is an alias. */
  aliased: boolean;
  from: number;
  to: number;
}

/** Level is one query or write of a statement, its subqueries' own tables apart. */
export interface Level {
  /** tokens are the level's own, at its depth: of what stands in parentheses, the parentheses alone. */
  tokens: Token[];
  sources: Source[];
  /** sure is a list of tables read whole: nothing in it stood where it was not expected. */
  sure: boolean;
  /** merges is a join after which a * is not each table's columns in turn: USING, NATURAL, SEMI, or ANTI. */
  merges: boolean;
}

const word = (text: string) => new Set(text.split(" "));

const SET_OPERATORS = word("UNION INTERSECT EXCEPT MINUS");
const VERBS = word("SELECT UPDATE DELETE INSERT MERGE");
/** NOT_A_VERB stand before UPDATE or DELETE where it begins nothing: a lock, a key's rule, an upsert, a MERGE. */
const NOT_A_VERB = word("FOR ON DO KEY THEN OF AFTER BEFORE OR GRANT REVOKE DENY");
/** ENDS are the words after which a list of tables is over. */
const ENDS = word(
  "WHERE GROUP HAVING WINDOW ORDER LIMIT OFFSET FETCH FOR QUALIFY OPTION SET RETURNING OUTPUT WHEN VALUES PREWHERE " +
    "SETTINGS FORMAT CONNECT START INTO PLAN ROWS LOCK",
);
const JOIN_WORDS = word(
  "NATURAL INNER LEFT RIGHT FULL OUTER CROSS SEMI ANTI ASOF ANY ALL GLOBAL LOCAL HASH LOOP MERGE",
);
const JOINS = word("JOIN STRAIGHT_JOIN APPLY");
/** AFTER_A_TABLE may follow a table's name and are no alias of it. */
const AFTER_A_TABLE = word(
  "ON USING WITH USE FORCE IGNORE TABLESAMPLE PARTITION FINAL SAMPLE INDEXED NOT PIVOT UNPIVOT LATERAL ARRAY AS MATCH_RECOGNIZE",
);
const MODIFIERS = word("ONLY LOW_PRIORITY QUICK IGNORE");

export function nameOf(token: Token): Name {
  if (token.kind !== "quoted") {
    return { text: token.text, quoted: false, written: token.text };
  }
  const close = token.text.at(-1)!;
  return {
    text: token.text.slice(1, -1).replaceAll(close + close, close),
    quoted: true,
    written: token.text,
  };
}

const isName = (token: Token | undefined): token is Token =>
  token !== undefined && (token.kind === "word" || token.kind === "quoted");

const isMark = (token: Token | undefined, text: string): boolean =>
  token !== undefined && token.kind === "mark" && token.text === text;

const sameName = (a: Name, b: Name) => a.text.toLowerCase() === b.text.toLowerCase();

/**
 * levelAt is the query or the write a position is in, with the tables it names. Undefined is a position in none, such
 * as before the first word. A statement half typed is read as far as it goes.
 */
export function levelAt(statement: Token[], pos: number): Level | undefined {
  // The parentheses open at pos, outermost first, each with where its inside begins.
  const open: number[] = [];
  for (let i = 0; i < statement.length && statement[i]!.to <= pos; i++) {
    if (isMark(statement[i], "(")) {
      open.push(i + 1);
    } else if (isMark(statement[i], ")")) {
      open.pop();
    }
  }
  const queries = [
    0,
    ...open.filter((i) =>
      ["SELECT", "WITH", "UPDATE", "DELETE", "INSERT"].includes(statement[i]?.upper ?? ""),
    ),
  ];
  const hidden: Name[] = [];
  let level: Token[] = [];
  for (const start of queries) {
    level = insideOf(statement, start);
    hidden.push(...withNames(level));
  }
  const segment = segmentAt(level, pos);
  return segment && read(segment, hidden);
}

/** insideOf are the tokens from start to the end of its parentheses, at its own depth. */
function insideOf(statement: Token[], start: number): Token[] {
  const depth = statement[start]?.depth ?? 0;
  const out: Token[] = [];
  for (let i = start; i < statement.length; i++) {
    const token = statement[i]!;
    if (token.depth < depth) {
      break;
    }
    if (token.depth === depth) {
      out.push(token);
    }
  }
  return out;
}

/** withNames are the names a level's WITH gives its queries, which hide the tables of those names. */
function withNames(level: Token[]): Name[] {
  if (level[0]?.upper !== "WITH") {
    return [];
  }
  const out: Name[] = [];
  let i = level[1]?.upper === "RECURSIVE" ? 2 : 1;
  while (isName(level[i])) {
    out.push(nameOf(level[i]!));
    while (i < level.length && !isMark(level[i], ",")) {
      if (VERBS.has(level[i]!.upper)) {
        return out;
      }
      i++;
    }
    i++;
  }
  return out;
}

/** segmentAt cuts a level at its set operators and at each verb, and is the piece that holds pos. */
function segmentAt(level: Token[], pos: number): Token[] | undefined {
  let start: number | undefined;
  let end = level.length;
  for (let i = 0; i < level.length; i++) {
    const token = level[i]!;
    const cut = SET_OPERATORS.has(token.upper) && !isMark(level[i - 1], "*");
    if (!cut && !beginsVerb(level, i)) {
      continue;
    }
    if (token.from >= pos) {
      end = i;
      break;
    }
    start = cut ? undefined : i;
  }
  return start === undefined ? undefined : level.slice(start, end);
}

function beginsVerb(level: Token[], i: number): boolean {
  const upper = level[i]!.upper;
  if (!VERBS.has(upper) || isMark(level[i - 1], ".")) {
    return false;
  }
  if (upper === "UPDATE" || upper === "DELETE") {
    return !NOT_A_VERB.has(level[i - 1]?.upper ?? "") && !isMark(level[i - 1], ",");
  }
  return upper !== "MERGE" || level[i + 1]?.upper !== "JOIN";
}

/** read reads the tables of one query or write, whose verb is its first token. */
function read(tokens: Token[], hidden: Name[]): Level {
  const reader = new Reader(tokens, hidden);
  switch (tokens[0]!.upper) {
    case "SELECT":
      reader.from(1);
      break;
    case "UPDATE":
      reader.from(reader.target(reader.modifiers(1), false));
      break;
    case "DELETE":
      reader.delete();
      break;
    case "MERGE":
      reader.target(tokens[1]?.upper === "INTO" ? 2 : 1, true);
      break;
    default:
      reader.sure = false;
  }
  return { tokens, sources: reader.sources, sure: reader.sure, merges: reader.merges };
}

class Reader {
  sources: Source[] = [];
  sure = true;
  merges = false;

  constructor(
    private readonly tokens: Token[],
    private readonly hidden: Name[],
  ) {}

  /** from reads the list after the next FROM, and any after it: T-SQL's DELETE FROM t FROM …. */
  from(i: number): void {
    for (; i < this.tokens.length; i++) {
      if (this.tokens[i]!.upper === "FROM" && this.tokens[i - 1]?.upper !== "DISTINCT") {
        this.replace(() => (i = this.list(i + 1, false)));
        i--;
      }
    }
  }

  delete(): void {
    let i = this.modifiers(1);
    if (this.tokens[i]?.upper === "FROM") {
      i++;
    }
    this.from(this.target(this.modifiers(i), true));
  }

  modifiers(i: number): number {
    for (;;) {
      const upper = this.tokens[i]?.upper ?? "";
      if (MODIFIERS.has(upper)) {
        i++;
      } else if (upper === "OR") {
        i += 2;
      } else if (upper === "TOP") {
        i += isMark(this.tokens[i + 1], "(") ? 3 : 2;
        if (this.tokens[i]?.upper === "PERCENT") {
          i++;
        }
      } else {
        return i;
      }
    }
  }

  /** target reads the table a write names, and with using the list its USING gives. */
  target(i: number, using: boolean): number {
    i = this.list(i, using);
    if (using && this.tokens[i]?.upper === "USING") {
      this.replace(() => (i = this.list(i + 1, false)));
    }
    return i;
  }

  /** replace drops from what was read each entry a later list names again: DELETE o FROM orders o. */
  private replace(readMore: () => void): void {
    const before = this.sources;
    this.sources = [];
    readMore();
    const again = (s: Source) =>
      this.sources.some(
        (later) =>
          s.handle !== undefined &&
          ((later.handle !== undefined && sameName(later.handle, s.handle)) ||
            (later.table !== undefined && sameName(later.table.name, s.handle))),
      );
    this.sources = [...before.filter((s) => !again(s)), ...this.sources];
  }

  /** list reads entries from i to the end of the list, and is where it ends. using ends it at a USING of tables. */
  list(i: number, using: boolean): number {
    let expects = true;
    let joined = false;
    while (i < this.tokens.length) {
      const token = this.tokens[i]!;
      const called = isMark(this.tokens[i + 1], "(");
      if (ENDS.has(token.upper) || token.upper === "FROM") {
        return i;
      }
      if (JOINS.has(token.upper) && !called) {
        expects = true;
        joined = true;
        i++;
      } else if (isMark(token, ",")) {
        expects = true;
        i++;
      } else if (token.upper === "NATURAL" || (token.upper === "ARRAY" && !expects)) {
        this.merges ||= token.upper === "NATURAL";
        this.sure &&= token.upper === "NATURAL";
        i++;
      } else if (JOIN_WORDS.has(token.upper) && !called) {
        this.merges ||= token.upper === "SEMI" || token.upper === "ANTI";
        i++;
      } else if (token.upper === "ON") {
        i = this.condition(i + 1);
        expects = false;
      } else if (token.upper === "USING") {
        if (using && !joined) {
          return i;
        }
        this.merges = true;
        i++;
        while (isMark(this.tokens[i], "(") || isMark(this.tokens[i], ")")) {
          i++;
        }
        expects = false;
      } else if (expects) {
        const next = this.entry(i);
        this.sure &&= next > i;
        i = Math.max(next, i + 1);
        expects = false;
      } else {
        this.sure = false;
        i++;
      }
    }
    return i;
  }

  /** condition passes an ON's condition: up to the next join, comma, or end of the list. */
  private condition(i: number): number {
    for (; i < this.tokens.length; i++) {
      const { upper } = this.tokens[i]!;
      const called = isMark(this.tokens[i + 1], "(");
      if (
        isMark(this.tokens[i], ",") ||
        ENDS.has(upper) ||
        upper === "ON" ||
        upper === "USING" ||
        (upper === "FROM" && this.tokens[i - 1]?.upper !== "DISTINCT") ||
        (!called && (JOINS.has(upper) || JOIN_WORDS.has(upper)))
      ) {
        return i;
      }
    }
    return i;
  }

  /** entry reads one entry at i and what follows its name, and is where it ends; i itself is none. */
  private entry(i: number): number {
    const start = this.tokens[i]!;
    let table: Source["table"];
    if (start.upper === "LATERAL" || start.upper === "ONLY") {
      i++;
    }
    if (isMark(this.tokens[i], "(")) {
      i += 2;
    } else if (isName(this.tokens[i])) {
      const parts = [nameOf(this.tokens[i]!)];
      i++;
      let odd = false;
      while (isMark(this.tokens[i], ".")) {
        i++;
        if (isName(this.tokens[i])) {
          parts.push(nameOf(this.tokens[i]!));
          i++;
        } else {
          odd = true;
        }
      }
      if (isMark(this.tokens[i], "(")) {
        i += 2;
      } else if (!odd && parts.length <= 2) {
        const [schema, name] = parts.length === 2 ? parts : [undefined, parts[0]!];
        if (schema || !this.hidden.some((h) => sameName(h, name!))) {
          table = { schema, name: name! };
        }
      }
      if (parts.length > 0 && !odd) {
        this.sources.push({
          table,
          handle: parts.at(-1),
          aliased: false,
          from: start.from,
          to: this.tokens[i - 1]?.to ?? start.to,
        });
        return this.alias(this.after(i));
      }
    } else {
      return i;
    }
    this.sources.push({ aliased: false, from: start.from, to: this.tokens[i - 1]?.to ?? start.to });
    return this.alias(i);
  }

  /** alias reads the last entry's alias at i, and what may follow it. */
  private alias(i: number): number {
    const source = this.sources.at(-1)!;
    const as = this.tokens[i]?.upper === "AS";
    const token = this.tokens[as ? i + 1 : i];
    if (
      isName(token) &&
      (token.kind === "quoted" ||
        !(
          ENDS.has(token.upper) ||
          JOINS.has(token.upper) ||
          JOIN_WORDS.has(token.upper) ||
          AFTER_A_TABLE.has(token.upper) ||
          token.upper === "FROM"
        ))
    ) {
      source.handle = nameOf(token);
      source.aliased = true;
      source.to = token.to;
      i += as ? 2 : 1;
      // A list after the alias names the columns anew.
      if (isMark(this.tokens[i], "(")) {
        source.table = undefined;
        i += 2;
      }
    } else if (as) {
      i++;
    }
    return this.after(i);
  }

  /** after passes what may follow a table and changes neither its columns nor its name: hints and samples. */
  private after(i: number): number {
    for (;;) {
      const upper = this.tokens[i]?.upper ?? "";
      const next = this.tokens[i + 1];
      if ((upper === "WITH" || upper === "PARTITION" || upper === "SAMPLE") && isMark(next, "(")) {
        i += 3;
      } else if (upper === "FINAL") {
        i++;
      } else if ((upper === "USE" || upper === "FORCE" || upper === "IGNORE") && next) {
        i += 2;
        while (i < this.tokens.length && !isMark(this.tokens[i], ")")) {
          i++;
        }
        i++;
      } else if (upper === "TABLESAMPLE" && isMark(this.tokens[i + 2], "(")) {
        i += 4;
      } else if (upper === "INDEXED" && next?.upper === "BY") {
        i += 3;
      } else if (upper === "NOT" && next?.upper === "INDEXED") {
        i += 2;
      } else {
        return i;
      }
    }
  }
}

/** Star is a * that is an item of a SELECT: it stands for a table's columns, or for every table's. */
export interface Star {
  from: number;
  to: number;
  /** qualifier is what stands before its dot, as written; undefined is a bare *. */
  qualifier?: string;
  /** merges is its level's. */
  merges: boolean;
  sources: Source[];
  /** sure is a star whose every source is a table's own name, each called by a name of its own. */
  sure: boolean;
}

const BEFORE_AN_ITEM = word(
  "SELECT DISTINCT ALL DISTINCTROW SQL_NO_CACHE SQL_CALC_FOUND_ROWS STRAIGHT_JOIN PERCENT TIES",
);
const COUNTS = word("TOP FIRST SKIP LIMIT");

/** starAt is the * that ends at pos, where it is an item of a SELECT. */
export function starAt(statement: Token[], pos: number): Star | undefined {
  const level = levelAt(statement, pos);
  if (!level || level.tokens[0]!.upper !== "SELECT") {
    return undefined;
  }
  const { tokens, sources } = level;
  const at = tokens.findIndex((t) => t.to === pos && isMark(t, "*"));
  if (at < 1) {
    return undefined;
  }
  const next = tokens[at + 1];
  if (!isMark(next, ",") && next?.upper !== "FROM" && next?.upper !== "INTO") {
    return undefined;
  }
  let first = at;
  const parts: Name[] = [];
  while (isMark(tokens[first - 1], ".") && isName(tokens[first - 2])) {
    parts.unshift(nameOf(tokens[first - 2]!));
    first -= 2;
  }
  if (!beginsItem(tokens, first) || tokens.slice(1, first).some((t) => t.upper === "FROM")) {
    return undefined;
  }
  const star = { from: tokens[first]!.from, to: pos, merges: level.merges };
  if (parts.length === 0) {
    const names = sources.map((s) => s.handle?.text.toLowerCase());
    const sure =
      level.sure &&
      !level.merges &&
      sources.length > 0 &&
      sources.every((s) => s.table) &&
      new Set(names).size === names.length;
    return { ...star, sources, sure };
  }
  const named = sources.filter(
    (s) =>
      s.handle !== undefined &&
      sameName(s.handle, parts.at(-1)!) &&
      (parts.length === 1 ||
        (parts.length === 2 &&
          !s.aliased &&
          s.table?.schema !== undefined &&
          sameName(s.table.schema, parts[0]!))),
  );
  return {
    ...star,
    qualifier: parts.map((p) => p.written).join("."),
    sources: named,
    sure: named.length === 1 && named[0]!.table !== undefined,
  };
}

/** beginsItem reports that what stands before tokens[i] is where an item of the SELECT begins. */
function beginsItem(tokens: Token[], i: number): boolean {
  const before = tokens[i - 1];
  if (isMark(before, ",") || BEFORE_AN_ITEM.has(before?.upper ?? "")) {
    return true;
  }
  // SELECT TOP 10 *, TOP (10) *, FIRST 10 *, and DISTINCT ON (a) *.
  if (before?.kind === "literal") {
    return COUNTS.has(tokens[i - 2]?.upper ?? "");
  }
  if (isMark(before, ")")) {
    const word = tokens[i - 3]?.upper ?? "";
    return COUNTS.has(word) || (word === "ON" && tokens[i - 4]?.upper === "DISTINCT");
  }
  return false;
}

/** Joining is a place where a join is being written. */
export interface Joining {
  /** on is after ON, where the condition alone is missing; otherwise it is after JOIN. */
  on: boolean;
  /** from is where the word being typed begins; pos itself where none is. */
  from: number;
  /** before are the tables written before the one being joined. */
  before: Source[];
  /** joined is the table before ON. */
  joined?: Source;
}

/** joinAt is the join being written at pos: after JOIN or ON, a word begun or none, and nothing after it yet. */
export function joinAt(statement: Token[], pos: number): Joining | undefined {
  const level = levelAt(statement, pos);
  if (!level) {
    return undefined;
  }
  const { tokens, sources } = level;
  const typed = tokens.findIndex((t) => t.from < pos && t.to >= pos && isName(t));
  const at = typed >= 0 ? typed : tokens.findLastIndex((t) => t.to <= pos) + 1;
  const from = typed >= 0 ? tokens[typed]!.from : pos;
  const before = tokens[at - 1];
  // The word before pos may be in a parenthesis this level passed over.
  if (!before || statement.some((t) => t.from >= before.to && t.to <= from)) {
    return undefined;
  }
  const next = tokens[typed >= 0 ? at + 1 : at];
  const free =
    next === undefined ||
    (next.kind === "word" &&
      (ENDS.has(next.upper) || JOINS.has(next.upper) || JOIN_WORDS.has(next.upper)));
  const on = before.upper === "ON";
  const how = tokens[at - 2]?.upper;
  if (
    !free ||
    (!on && (before.upper !== "JOIN" || how === "CROSS" || how === "NATURAL" || how === "ARRAY"))
  ) {
    return undefined;
  }
  const written = sources.filter((s) => s.to <= before.from);
  const joined = on ? written.pop() : undefined;
  if (written.length === 0 || (on && !joined)) {
    return undefined;
  }
  return { on, from, before: written, joined };
}
