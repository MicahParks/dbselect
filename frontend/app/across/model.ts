import { create } from "@bufbuild/protobuf";
import type { SQLNamespace } from "@codemirror/lang-sql";

import type { AcrossSource, LargeReads, SourceRead } from "~/gen/dbselect/v1/across_pb";
import type { Relation, Schema } from "~/gen/dbselect/v1/catalog_pb";
import { Engine, EngineTraitsSchema } from "~/gen/dbselect/v1/connection_pb";
import { bareIdent } from "~/lib/syntax";
import { formatCount } from "~/lib/text";

/** ACROSS is what the app calls a query across connections where it is one thing among others: a menu, the palette. */
export const ACROSS = "Query across connections";

/** MANY_ELSEWHERE is why a query across connections does not run on many databases, and where that is done. */
export const MANY_ELSEWHERE =
  "This statement already reads several connections. To repeat one statement on each of many databases, use a connection's own query tab.";

/** acrossTraits are the traits of the connection that reads the others: no engine the server lists has them. */
export const acrossTraits = create(EngineTraitsSchema, {
  engine: Engine.ACROSS,
  editorDialect: "SQLite",
  formatDialect: "sqlite",
});

export function isAcross(connection: { engine: Engine }): boolean {
  return connection.engine === Engine.ACROSS;
}

/** unquoted is a connection's name in SQL without the double quotes it may stand in. */
export function unquoted(sqlName: string): string {
  return sqlName.startsWith('"') && sqlName.endsWith('"') && sqlName.length > 1
    ? sqlName.slice(1, -1).replaceAll('""', '"')
    : sqlName;
}

const bare = (name: string) => bareIdent(Engine.ACROSS, name);

/**
 * tableParts are a relation's names after its connection's: its own, or its schema's and its own where the schema
 * is not the connection's default. A name that holds a point is one name unless both its halves are plain.
 */
export function tableParts(relation: string): string[] {
  const dot = relation.indexOf(".");
  if (dot <= 0 || dot === relation.length - 1) {
    return [relation];
  }
  const parts = [relation.slice(0, dot), relation.slice(dot + 1)];
  return parts.every((part) => bare(part) === part) ? parts : [relation];
}

/** written is a table as a statement names it: shop_eu.orders, shop_eu.sales.orders, "Shop EU"."order lines". */
export function written(sqlName: string, relation: string): string {
  return [sqlName, ...tableParts(relation).map(bare)].join(".");
}

/** Listed is a connection a statement may name with its tables, as the catalog of the query across them lists it. */
export interface Listed {
  source: AcrossSource;
  relations: Relation[];
}

/** listedOf puts each open, readable connection beside its tables. The catalog names a schema as its connection is saved. */
export function listedOf(sources: AcrossSource[], schemas: Schema[] | undefined): Listed[] {
  const byName = new Map((schemas ?? []).map((schema) => [schema.name, schema.relations]));
  return sources
    .filter((source) => source.connectionId !== "" && source.unreadable === "")
    .map((source) => ({ source, relations: byName.get(source.name) ?? [] }));
}

/**
 * namespaceOf is what the editor completes from: each connection by its name in SQL, its tables under it, and the
 * tables of its other schemas under theirs.
 */
export function namespaceOf(listed: Listed[]): SQLNamespace {
  const out: Record<string, Record<string, SQLNamespace>> = {};
  for (const { source, relations } of listed) {
    const tables: Record<string, SQLNamespace> = {};
    for (const relation of relations) {
      const [first = "", second] = tableParts(relation.name);
      if (second === undefined) {
        tables[first] = relation.columns;
        continue;
      }
      const schema = tables[first];
      if (schema === undefined) {
        tables[first] = { [second]: relation.columns };
      } else if (!Array.isArray(schema)) {
        (schema as Record<string, SQLNamespace>)[second] = relation.columns;
      }
    }
    out[unquoted(source.sqlName)] = tables;
  }
  return out;
}

/** Example is a statement a customer can run as it stands, and what it shows. */
export interface Example {
  sql: string;
  /** joins is a statement that joins two connections' tables; false is one table, for want of a pair. */
  joins: boolean;
}

/** singular is a table's name as a column that points at it begins: customers' customer, categories' category. */
function singular(name: string): string {
  const lower = name.toLowerCase();
  if (lower.endsWith("ies")) {
    return `${lower.slice(0, -3)}y`;
  }
  if (lower.endsWith("ses") || lower.endsWith("xes")) {
    return lower.slice(0, -2);
  }
  return lower.endsWith("s") ? lower.slice(0, -1) : lower;
}

const lastPart = (relation: string) => tableParts(relation).at(-1) ?? relation;

/** shownColumn is the column that says most of a row to a reader: a name, a title, else the first that is no key. */
function shownColumn(relation: Relation, but: string): string | undefined {
  const columns = relation.columns.filter((c) => c !== but);
  return (
    columns.find((c) => /^(name|title|email|label|description)$/i.test(c)) ??
    columns.find((c) => !/(^|_)id$/i.test(c)) ??
    columns[0]
  );
}

/** How far exampleOf looks: a catalog may hold thousands of tables. */
const LOOKED = 150;

interface Pair {
  one: Listed;
  parent: Relation;
  many: Listed;
  child: Relation;
  /** key and reference are the parent's column and the child's that holds its values. */
  key: string;
  reference: string;
}

function pairOf(listed: Listed[]): Pair | undefined {
  for (const one of listed) {
    for (const parent of one.relations.slice(0, LOOKED)) {
      const key = parent.columns.find((c) => c.toLowerCase() === "id");
      if (key === undefined) {
        continue;
      }
      const wanted = `${singular(lastPart(parent.name))}_id`;
      for (const many of listed) {
        if (many === one) {
          continue;
        }
        for (const child of many.relations.slice(0, LOOKED)) {
          const reference = child.columns.find((c) => c.toLowerCase() === wanted);
          if (reference !== undefined) {
            return { one, parent, many, child, key, reference };
          }
        }
      }
    }
  }
  return undefined;
}

/**
 * exampleOf writes a statement over the customer's own open connections: a join of two tables of two connections
 * where one holds the other's id under its name (invoices.customer_id, customers.id), else the first table alone.
 */
export function exampleOf(listed: Listed[]): Example | undefined {
  const pair = pairOf(listed);
  if (pair) {
    const { one, parent, many, child, key, reference } = pair;
    const first = lastPart(parent.name).charAt(0).toLowerCase() || "a";
    const second = lastPart(child.name).charAt(0).toLowerCase() || "b";
    const [a, b] = first === second || !/[a-z]/.test(first + second) ? ["a", "b"] : [first, second];
    const shown = [
      [a, shownColumn(parent, key)],
      [b, shownColumn(child, reference)],
    ]
      .filter(([, column]) => column !== undefined)
      .map(([alias, column]) => `${alias}.${bare(column!)}`);
    return {
      joins: true,
      sql: [
        `SELECT ${shown.length > 0 ? shown.join(", ") : "*"}`,
        `FROM ${written(one.source.sqlName, parent.name)} ${a}`,
        `JOIN ${written(many.source.sqlName, child.name)} ${b} ON ${b}.${bare(reference)} = ${a}.${bare(key)}`,
        "LIMIT 100",
      ].join("\n"),
    };
  }
  const alone = listed.find((l) => l.relations.length > 0);
  const table = alone?.relations[0];
  if (!alone || !table) {
    return undefined;
  }
  return {
    joins: false,
    sql: `SELECT *\nFROM ${written(alone.source.sqlName, table.name)}\nLIMIT 100`,
  };
}

/** How is the way a table's rows come: read once, fetched by the keys of the tables before it, or held whole. */
export type How = "once" | "keys" | "whole";

export function howOf(read: Pick<SourceRead, "byKeys" | "whole">): How {
  return read.byKeys ? "keys" : read.whole ? "whole" : "once";
}

/** howWords is each way in the chip's few words, and said whole. */
export const howWords: Record<How, { short: string; long: string }> = {
  once: { short: "read once", long: "Read once, row by row, as the statement goes through it." },
  keys: {
    short: "by keys",
    long: "Fetched by the keys of the tables before it, up to 500 at a time.",
  },
  whole: {
    short: "in memory",
    long: "Its rows are held in memory before the first row of the result.",
  },
};

/** ASKS_FROM is how many rows of one table a run asks about before it reads them: the server's own line. */
export const ASKS_FROM = 1_000_000;

/** roughly writes an estimate as a person says it: 32, 4,200, 1.3 million. */
export function roughly(rows: number): string {
  if (rows >= 999_500) {
    const millions = rows / 1_000_000;
    return `${millions >= 100 ? Math.round(millions) : Number(millions.toFixed(1))} million`;
  }
  if (rows >= 10_000) {
    return formatCount(Math.round(rows / 1000) * 1000);
  }
  if (rows >= 1000) {
    return formatCount(Math.round(rows / 100) * 100);
  }
  return formatCount(Math.max(Math.round(rows), rows > 0 ? 1 : 0));
}

/**
 * expects is what a plan says of a read's rows: about how many come, or for one by keys how many the table has, since
 * only those its keys name come. Empty where the database does not say.
 */
export function expects(read: Pick<SourceRead, "estimatedRows" | "byKeys" | "whole">): string {
  if (read.estimatedRows < 0) {
    return "";
  }
  const rows = roughly(read.estimatedRows);
  const noun = Math.round(read.estimatedRows) === 1 ? "row" : "rows";
  return read.byKeys ? `of about ${rows} ${noun}` : `about ${rows} ${noun}`;
}

/** large is a read that holds a table of so many rows that a run asks first. */
export function large(read: Pick<SourceRead, "estimatedRows" | "whole">): boolean {
  return read.whole && read.estimatedRows > ASKS_FROM;
}

/** anyOf joins words as a choice: "a", "a or b", "a, b, or c". */
export function anyOf(words: string[]): string {
  return words.length < 3
    ? words.join(" or ")
    : `${words.slice(0, -1).join(", ")}, or ${words.at(-1)}`;
}

/** askedAt is which of a refusal's reads is of the table it names, -1 where none is. */
export function askedAt(asks: Pick<LargeReads, "reads" | "table">): number {
  return asks.reads.findIndex(
    (read) =>
      !read.byKeys &&
      asks.table.startsWith(`${read.connection}.`) &&
      asks.table.endsWith(`.${read.table}`),
  );
}

/**
 * largeWords say which table a run asks about, as the statement names it, how many of its rows are read once the
 * conditions sent to its database are met, whether they are held in memory as well, why, and what to write to read
 * fewer. A negative count is a table whose database does not say: the run was stopped at the size it asks from.
 */
export function largeWords(
  asks: Pick<LargeReads, "reads" | "table" | "rows" | "filterBy">,
  sources: AcrossSource[],
): { table: string; size: string; held: boolean; why: string[]; filter: string } {
  const read = asks.reads[askedAt(asks)];
  const size =
    asks.rows < 0 ? `more than ${formatCount(ASKS_FROM)} rows` : `about ${roughly(asks.rows)} rows`;
  const filter =
    asks.filterBy.length > 0
      ? `To read fewer, add a condition on its ${anyOf(asks.filterBy)} to WHERE.`
      : "To read fewer, add a condition on one of its columns to WHERE.";
  return {
    table: read ? tableOf(read, sources) : asks.table,
    size,
    held: read?.whole ?? false,
    why: read?.kept ?? [],
    filter,
  };
}

/** tableOf is a read's table as the plan names it: its connection's name in SQL, then its own. */
export function tableOf(
  read: Pick<SourceRead, "connection" | "connectionId" | "schema" | "table">,
  sources: AcrossSource[],
): string {
  const source = sources.find(
    (s) =>
      (read.connectionId !== "" && s.connectionId === read.connectionId) ||
      s.name === read.connection,
  );
  const name = source?.sqlName ?? bare(read.connection);
  const parts =
    source && source.defaultSchema === read.schema ? [read.table] : [read.schema, read.table];
  return [name, ...parts.filter((part) => part !== "").map(bare)].join(".");
}

/** Totals are what a statement's reads come to. */
export interface Totals {
  tables: number;
  connections: number;
  rows: bigint;
  bytes: bigint;
  times: bigint;
}

export function totalsOf(reads: SourceRead[]): Totals {
  return {
    tables: reads.length,
    connections: new Set(reads.map((r) => r.connectionId || r.connection)).size,
    rows: reads.reduce((sum, r) => sum + r.rows, 0n),
    bytes: reads.reduce((sum, r) => sum + r.bytes, 0n),
    times: reads.reduce((sum, r) => sum + r.times, 0n),
  };
}

/**
 * named finds the connections a statement written for one connection names before a point, where the name is no
 * schema, table, or alias of its own: billing in billing.invoices. taken are the names the connection's own catalog
 * and the statement give a meaning to, in lower case.
 */
export function named(sql: string, sources: AcrossSource[], taken: Set<string>): AcrossSource[] {
  if (sources.length === 0 || !sql.includes(".")) {
    return [];
  }
  // Text in quotes and comments names nothing; a quoted name is kept by its content.
  const code = sql.replace(/--[^\n]*|\/\*[\s\S]*?\*\//g, " ").replace(/'(?:[^']|'')*'/g, "''");
  const aliases = new Set<string>();
  for (const match of code.matchAll(
    /\b(?:from|join)\s+(?:[\w."`[\]]+)\s+(?:as\s+)?([A-Za-z_]\w*)/gi,
  )) {
    aliases.add(match[1]!.toLowerCase());
  }
  const found: AcrossSource[] = [];
  for (const match of code.matchAll(/(?:"((?:[^"]|"")+)"|\b([A-Za-z_]\w*))\s*\.\s*(?=["`[\w])/g)) {
    const before = code.charAt(match.index - 1);
    if (before === "." || before === '"') {
      continue;
    }
    const quoted = match[1]?.replaceAll('""', '"');
    const word = (quoted ?? match[2] ?? "").toLowerCase();
    if (taken.has(word) || aliases.has(word)) {
      continue;
    }
    const source = sources.find((s) =>
      quoted !== undefined
        ? s.name.toLowerCase() === word || unquoted(s.sqlName).toLowerCase() === word
        : s.sqlName.toLowerCase() === word,
    );
    if (source && !found.includes(source)) {
      found.push(source);
    }
  }
  return found;
}
