import type { Schema } from "~/gen/dbselect/v1/catalog_pb";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { reserved } from "~/lib/reserved";
import { bareIdent, filedSchemas, fold } from "~/lib/syntax";
import { nameOf, type Joining, type Name, type Source, type Star } from "./resolve";
import type { Statement } from "./tokens";

/** Known is what the editor knows of the database its names are read against. */
export interface Known {
  engine: Engine;
  /** defaultSchema is where a bare name is looked up; undefined is a document that may have moved it. */
  defaultSchema?: string;
  schemas: Schema[];
  /** hidden are bare names, in lower case, that are not the catalog's here: temporary tables the document makes. */
  hidden?: ReadonlySet<string>;
}

/** Table is a relation of the catalog a statement names. */
interface Table {
  schema: string;
  name: string;
  columns: string[];
  starOmits: string[];
}

/** keepsCase is an engine whose bare names match in their own case alone. */
const keepsCase = (engine: Engine) => engine === Engine.CLICKHOUSE;

const TEMPORARY = new Set(["TEMP", "TEMPORARY"]);

/** knownFrom is what is known of the database in a document that may move its bare names: with USE, a search path, or a temporary table. */
export function knownFrom(known: Known, statements: Statement[]): Known {
  const hidden = new Set<string>();
  let moved = false;
  for (const { tokens } of statements) {
    const lead = tokens[0]?.upper;
    if (lead === "USE") {
      moved = true;
    } else if (lead === "SET" || lead === "ALTER") {
      moved ||=
        tokens.some((t) => /^(SEARCH_PATH|CURRENT_SCHEMA|SCHEMA)$/.test(t.upper)) &&
        (lead === "SET" || tokens[1]?.upper === "SESSION");
    } else if (lead === "CREATE" && tokens.slice(1, 5).some((t) => TEMPORARY.has(t.upper))) {
      let at = tokens.findIndex((t) => t.upper === "TABLE" || t.upper === "VIEW") + 1;
      while (["IF", "NOT", "EXISTS"].includes(tokens[at]?.upper ?? "")) {
        at++;
      }
      const name = tokens[at];
      if (name) {
        hidden.add(nameOf(name).text.toLowerCase());
      }
    }
  }
  return { ...known, hidden, defaultSchema: moved ? undefined : known.defaultSchema };
}

/** picks is the one of names a written name means: as the engine folds it, else its only match in any case. */
function picks<T extends { name: string }>(
  engine: Engine,
  among: T[],
  written: Name,
): T | undefined {
  const text = written.quoted ? written.text : fold(engine, written.text);
  const exact = among.find((one) => one.name === text);
  if (exact || keepsCase(engine) || fold(engine, "aA") !== "aA") {
    return exact;
  }
  const close = among.filter((one) => one.name.toLowerCase() === text.toLowerCase());
  return close.length === 1 ? close[0] : undefined;
}

/** tableOf is the relation an entry of a statement names, where the catalog has it and its columns. */
function tableOf(known: Known, source: Source): Table | undefined {
  const { engine, schemas } = known;
  if (!source.table) {
    return undefined;
  }
  const { schema, name } = source.table;
  if (
    !schema &&
    (known.defaultSchema === undefined || known.hidden?.has(name.text.toLowerCase()))
  ) {
    return undefined;
  }
  const within = filedSchemas(engine)
    ? schemas
    : [
        schema
          ? picks(engine, schemas, schema)
          : schemas.find((s) => s.name === known.defaultSchema),
      ].filter((s) => s !== undefined);
  const found = within.flatMap((s) => {
    const relation = picks(engine, s.relations, name);
    return relation ? [{ schema: s.name, relation }] : [];
  });
  // SQLite reads a temporary table before one of its name, so a name both have is not sure.
  const shadowed =
    engine === Engine.SQLITE &&
    !schema &&
    schemas.some((s) => s.name !== known.defaultSchema && picks(engine, s.relations, name));
  if (found.length !== 1 || shadowed) {
    return undefined;
  }
  const { relation } = found[0]!;
  return relation.columns.length === 0
    ? undefined
    : {
        schema: found[0]!.schema,
        name: relation.name,
        columns: relation.columns,
        starOmits: relation.starOmits,
      };
}

/** Expansion is a star's columns, as they will be written over it. */
export interface Expansion {
  from: number;
  to: number;
  columns: string[];
  /** of says whose they are: "orders", or "3 tables". */
  of: string;
}

/** noStar are the engines whose catalog does not hold every column a * returns. */
const noStar = new Set([Engine.DYNAMODB, Engine.ELASTICSEARCH, Engine.OPENSEARCH]);

/**
 * expandStar is the columns a star stands for, in their tables' order: each after its table's alias or name where
 * the statement has more than one table, and after what the star had before its dot. Undefined is a table not known.
 */
export function expandStar(known: Known, star: Star): Expansion | undefined {
  if (!star.sure || noStar.has(known.engine) || (star.merges && known.engine === Engine.ORACLE)) {
    return undefined;
  }
  const columns: string[] = [];
  const names: string[] = [];
  for (const source of star.sources) {
    const table = tableOf(known, source);
    if (!table) {
      return undefined;
    }
    names.push(table.name);
    const prefix = star.qualifier ?? (star.sources.length > 1 ? source.handle!.written : undefined);
    for (const column of table.columns) {
      if (!table.starOmits.includes(column)) {
        const name = bareIdent(known.engine, column);
        columns.push(prefix === undefined ? name : `${prefix}.${name}`);
      }
    }
  }
  return {
    from: star.from,
    to: star.to,
    columns,
    of: names.length === 1 ? names[0]! : `${names.length} tables`,
  };
}

/** unknownIn is the table that keeps a star from its columns, as the statement calls it. */
export function unknownIn(known: Known, star: Star): string | undefined {
  return star.sources.find((s) => s.handle && !tableOf(known, s))?.handle!.written;
}

const LINE = 80;

/** laidOut is a list of columns after before, the line's text up to them: on that line where it fits, else one a line. */
export function laidOut(columns: string[], before: string): string {
  const line = columns.join(", ");
  return before.length + line.length <= LINE
    ? line
    : columns.join(`,\n${before.replace(/[^\t]/g, " ")}`);
}

/** ForeignKey is a foreign key of the catalog, its columns and those they reference in the key's order. */
export interface ForeignKey {
  name: string;
  schema: string;
  table: string;
  columns: string[];
  refSchema: string;
  refTable: string;
  refColumns: string[];
}

/** JoinOffer is a join or its condition, written from a foreign key. */
export interface JoinOffer {
  /** text is what is written, and what the list shows. */
  text: string;
  key: string;
  /** pairs are the key's columns, from its own to the referenced: "orders.customer_id → customers.id". */
  pairs: string;
  /** again is a table the statement already has. */
  again: boolean;
}

const MOST = 20;

/** joinSchemas are the schemas whose foreign keys a join could be written from. */
export function joinSchemas(known: Known, joining: Joining): string[] {
  const named = [...joining.before, ...(joining.joined ? [joining.joined] : [])]
    .map((s) => tableOf(known, s)?.schema)
    .filter((s) => s !== undefined);
  return named.length === 0 ? [] : [...new Set([...named, known.defaultSchema ?? ""])];
}

interface End {
  schema: string;
  table: string;
  columns: string[];
}

/**
 * joinOffers are the joins a statement's foreign keys lead to at a place, the last table's keys first: after JOIN
 * the table with its condition, and after ON the condition alone.
 */
export function joinOffers(known: Known, joining: Joining, keys: ForeignKey[]): JoinOffer[] {
  const { engine } = known;
  const joined = joining.joined && tableOf(known, joining.joined);
  if (joining.on && !joined) {
    return [];
  }
  const taken = joining.before.map((s) => s.handle?.text.toLowerCase() ?? "");
  const every = joining.before.every((s) => s.aliased);
  const present = new Set<string>();
  for (const source of joining.before) {
    const table = tableOf(known, source);
    if (table) {
      present.add(`${table.schema}\0${table.name}`);
    }
  }
  const out: JoinOffer[] = [];
  const offer = (source: Source, near: End, far: End, key: ForeignKey) => {
    let handle: string;
    let lead = "";
    if (joined) {
      if (far.schema !== joined.schema || far.table !== joined.name) {
        return;
      }
      handle = joining.joined!.handle!.written;
    } else {
      const name = bareIdent(engine, far.table);
      const clashes = taken.includes(far.table.toLowerCase());
      handle = every || clashes ? aliasFor(engine, far.table, taken) : name;
      const table =
        far.schema === known.defaultSchema || filedSchemas(engine)
          ? name
          : `${bareIdent(engine, far.schema)}.${name}`;
      lead = `${table}${handle === name ? "" : ` ${handle}`} ON `;
    }
    const condition = far.columns
      .map(
        (column, i) =>
          `${handle}.${bareIdent(engine, column)} = ${source.handle!.written}.${bareIdent(engine, near.columns[i]!)}`,
      )
      .join(" AND ");
    const text = lead + condition;
    if (!out.some((o) => o.text === text)) {
      out.push({
        text,
        key: key.name,
        pairs: key.columns
          .map((c, i) => `${key.table}.${c} → ${key.refTable}.${key.refColumns[i]}`)
          .join(", "),
        again: present.has(`${far.schema}\0${far.table}`),
      });
    }
  };
  for (const source of joining.before.toReversed()) {
    const table = tableOf(known, source);
    if (!table) {
      continue;
    }
    const is = (end: End) => end.schema === table.schema && end.table === table.name;
    for (const key of keys) {
      if (key.columns.length === 0 || key.columns.length !== key.refColumns.length) {
        continue;
      }
      const own = { schema: key.schema, table: key.table, columns: key.columns };
      const ref = { schema: key.refSchema, table: key.refTable, columns: key.refColumns };
      if (is(own)) {
        offer(source, own, ref, key);
      }
      if (is(ref)) {
        offer(source, ref, own, key);
      }
    }
  }
  return [...out.filter((o) => !o.again), ...out.filter((o) => o.again)].slice(0, MOST);
}

/** aliasFor is a table's initials, with a number where they are taken or are a word of the engine's. */
function aliasFor(engine: Engine, table: string, taken: string[]): string {
  const initials = table
    .replace(/([a-z])([A-Z])/g, "$1_$2")
    .split(/[^A-Za-z0-9]+/)
    .map((part) => part.charAt(0).toLowerCase())
    .join("");
  const base = /^[a-z]/.test(initials) ? initials : "t";
  for (let n = 1; ; n++) {
    const alias = n === 1 ? base : `${base}${n}`;
    if (!taken.includes(alias) && !reserved(engine, alias)) {
      return alias;
    }
  }
}
