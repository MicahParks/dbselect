import type { DiagramForeignKey, DiagramTable, SchemaDiagram } from "~/gen/dbselect/v1/diagram_pb";
import { ConstraintKind } from "~/gen/dbselect/v1/catalog_pb";
import { withEntry } from "~/table/store";
import type { StructureChanges } from "~/table/structure";
import {
  idOf,
  keepColumn,
  keepKey,
  nameOf,
  newColumns,
  newKeys,
  newTable,
  removeKey,
  removeNewColumn,
  removeTable,
  type Staged,
} from "./design";
import type { Key, Listed, ListedColumn, Mark } from "./layout";

type Live = Pick<SchemaDiagram, "tables" | "foreignKeys" | "truncated">;

/** Problem is a staged change that cannot be applied as it is. */
export interface Problem {
  /** table is the box it is on. */
  table: string;
  /** column is the row it is on, by its id among the table's, and key the new key. */
  column?: string;
  key?: number;
  message: string;
  /** misfit is one the database outgrew, which remove takes back. The rest are not finished. */
  misfit: boolean;
  remove?: (s: Staged) => Staged;
}

const none: Live = { tables: [], foreignKeys: [], truncated: false } as unknown as Live;

/** rowId is a column's id among its table's rows: a new one's own, else the name the database has for it. */
export function rowId(column: { id: number }): string {
  return `\u0000${column.id}`;
}

/** columnsLeft is a table's columns as the changes leave them, by name, whichever they reference it by. */
function columnsLeft(s: Staged, live: ReadonlyMap<string, DiagramTable>, table: string): string[] {
  const edits = s.changes.get(table)?.columns;
  return [
    ...(live.get(table)?.columns ?? []).flatMap((c) => {
      const edit = edits?.get(c.name);
      return edit?.dropped ? [] : [edit?.rename ?? c.name];
    }),
    ...newColumns(s, table).map((c) => c.name),
  ];
}

const byName = (live: Live) => new Map(live.tables.map((t) => [t.name, t]));

/** boxOf is the box a new key references a table of the schema by, or nothing where no table has the name. */
function boxOf(s: Staged, tables: ReadonlySet<string>, name: string): string | undefined {
  const made = s.created.find((t) => t.name === name);
  return made ? idOf(made) : tables.has(name) ? name : undefined;
}

/**
 * problemsOf holds the staged changes to the tables the database has now: what was dropped or made there since, and
 * what is not finished here.
 */
export function problemsOf(s: Staged, schema: string, live: Live | undefined): Problem[] {
  const now = byName(live ?? none);
  const known = live !== undefined && !live.truncated;
  const out: Problem[] = [];
  const names = new Set(now.keys());
  const add = (p: Problem) => out.push(p);

  const keysOf = (table: string) => {
    const own = columnsLeft(s, now, table);
    const name = nameOf(s, table);
    for (const k of newKeys(s, table)) {
      const at = { table, key: k.id, remove: (all: Staged) => removeKey(all, table, k.id) };
      const lost = k.columns.find((c) => !own.includes(c));
      if (known && lost !== undefined) {
        add({ ...at, message: `${name}.${lost}, which this key names, is gone.`, misfit: true });
        continue;
      }
      if (k.kind !== ConstraintKind.FOREIGN_KEY) {
        continue;
      }
      if (k.referencedColumns.length !== k.columns.length || k.referencedColumns.includes("")) {
        const message =
          k.referencedColumns.length === 0
            ? `${k.referencedTable} has no primary key. Pick the columns this key references.`
            : `As many referenced columns as the key's own: ${k.columns.length}, in their order.`;
        add({ ...at, message, misfit: false });
        continue;
      }
      if (k.referencedSchema !== schema || !known) {
        continue;
      }
      const box = boxOf(s, names, k.referencedTable);
      const left = box === undefined ? [] : columnsLeft(s, now, box);
      const gone =
        box === undefined
          ? k.referencedTable
          : k.referencedColumns
              .filter((c) => !left.includes(c))
              .map((c) => `${k.referencedTable}.${c}`)[0];
      if (gone !== undefined) {
        add({ ...at, message: `${gone}, which this key references, is gone.`, misfit: true });
      }
    }
  };
  const typed = (table: string) => {
    for (const c of newColumns(s, table)) {
      if (c.dataType.trim() === "") {
        add({ table, column: rowId(c), message: `${nameOf(s, table)}.${c.name} needs a type.`, misfit: false }); // prettier-ignore
      }
    }
  };

  for (const t of s.created) {
    const table = idOf(t);
    if (names.has(t.name)) {
      add({
        table,
        message: `A table named ${t.name} now exists.`,
        misfit: true,
        remove: (all) => removeTable(all, schema, table),
      });
    }
    if (t.columns.length === 0) {
      add({ table, message: `${t.name} needs a column.`, misfit: false });
    }
    typed(table);
    keysOf(table);
  }
  for (const [table, c] of s.changes) {
    const has = now.get(table);
    if (!has) {
      if (known) {
        add({
          table,
          message: `${table} was dropped in the database.`,
          misfit: true,
          remove: (all) => ({ ...all, changes: withEntry(all.changes, table, undefined) }),
        });
      }
      continue;
    }
    if (c.rename !== "" && names.has(c.rename)) {
      add({
        table,
        message: `A table named ${c.rename} now exists.`,
        misfit: true,
        remove: (all) => withRename(all, table, ""),
      });
    }
    const columns = new Set(has.columns.map((column) => column.name));
    for (const [column, edit] of c.columns) {
      if (!columns.has(column) && !edit.dropped) {
        const message = `${table}.${column} was dropped in the database.`;
        add({ table, column, message, misfit: true, remove: (all) => keepColumn(all, table, column, { constraints: [], indexes: [] }) }); // prettier-ignore
      }
    }
    for (const column of c.newColumns) {
      if (columns.has(column.name)) {
        add({
          table,
          column: rowId(column),
          message: `${table}.${column.name} now exists in the database.`,
          misfit: true,
          remove: (all) => removeNewColumn(all, schema, table, column.id),
        });
      }
    }
    typed(table);
    keysOf(table);
  }
  return out;
}

function withRename(s: Staged, table: string, rename: string): Staged {
  const c = s.changes.get(table);
  return c ? { ...s, changes: withEntry(s.changes, table, { ...c, rename }) } : s;
}

/**
 * withoutDone takes off what the database already has: a drop of something no longer there. It says how many were.
 */
export function withoutDone(s: Staged, live: Live): { staged: Staged; done: number } {
  if (live.truncated) {
    return { staged: s, done: 0 };
  }
  const now = byName(live);
  let staged = s;
  let done = 0;
  for (const table of s.dropped) {
    if (!now.has(table)) {
      staged = { ...staged, dropped: new Set([...staged.dropped].filter((t) => t !== table)) };
      done += 1;
    }
  }
  for (const [table, c] of s.changes) {
    const has = now.get(table);
    if (!has) {
      continue;
    }
    for (const [column, edit] of c.columns) {
      if (edit.dropped && !has.columns.some((held) => held.name === column)) {
        staged = keepColumn(staged, table, column, { constraints: [], indexes: [] });
        done += 1;
      }
    }
    for (const [name, kind] of c.droppedConstraints) {
      const held = live.foreignKeys.some((k) => k.table === table && k.name === name);
      if (kind === ConstraintKind.FOREIGN_KEY && !held) {
        staged = keepKey(staged, table, name);
        done += 1;
      }
    }
  }
  return { staged, done };
}

const markOf = (c: StructureChanges | undefined): Mark | undefined => (c ? "changed" : undefined);

/**
 * designed is a schema's tables and keys as the staged changes leave them, each marked with what waits on it, for the
 * diagram to draw: every column of a table, and what is dropped still in its place.
 */
export function designed(
  live: Live,
  s: Staged,
  schema: string,
  problems: readonly Problem[],
): { tables: Listed[]; keys: Key[] } {
  const names = new Set(live.tables.map((t) => t.name));
  const misfits = problems.filter((p) => p.misfit);
  const misfit = (table: string, column?: string) =>
    misfits.some((p) => p.table === table && (column === undefined || p.column === column)) ||
    undefined;
  const lost = [...s.changes.keys()].filter((name) => !names.has(name));
  const keys: Key[] = [
    ...live.foreignKeys.map((k) => ({ ...k, mark: droppedKey(s, k) ? ("dropped" as const) : undefined })), // prettier-ignore
    ...[...s.created.map(idOf), ...s.changes.keys()].flatMap((table) =>
      newKeys(s, table)
        .filter((k) => k.kind === ConstraintKind.FOREIGN_KEY)
        .map((k): Key => {
          const here = k.referencedSchema === schema;
          return {
            id: k.id,
            name: k.name,
            table,
            columns: k.columns,
            referencedSchema: here ? "" : k.referencedSchema,
            referencedTable: here
              ? (boxOf(s, names, k.referencedTable) ?? k.referencedTable)
              : k.referencedTable,
            referencedColumns: k.referencedColumns,
            mark: "new",
            misfit: misfits.some((p) => p.key === k.id) || undefined,
          };
        }),
    ),
  ];
  // A key names its column by the name the changes leave it, and one of the database's by the name it has there.
  const foreign = new Set(
    keys.flatMap((k) => k.columns.map((c) => `${k.table}\u0000${k.id === undefined}\u0000${c}`)),
  );
  const isForeign = (table: string, was: string | undefined, name: string) =>
    foreign.has(`${table}\u0000false\u0000${name}`) ||
    (was !== undefined && foreign.has(`${table}\u0000true\u0000${was}`));

  const fresh = (table: string): ListedColumn[] =>
    newColumns(s, table).map((c) => ({
      id: rowId(c),
      name: c.name,
      dataType: c.dataType,
      primaryKey: c.key || newPrimary(s, table, c.name) === true,
      foreign: isForeign(table, undefined, c.name),
      mark: "new",
      misfit: misfit(table, rowId(c)),
    }));
  const tables: Listed[] = [
    ...live.tables.map((t): Listed => {
      const c = s.changes.get(t.name);
      return {
        id: t.name,
        name: nameOf(s, t.name),
        designed: true,
        others: 0,
        mark: s.dropped.has(t.name) ? "dropped" : markOf(c),
        misfit: misfit(t.name),
        columns: [
          ...t.columns.map((column): ListedColumn => {
            const edit = c?.columns.get(column.name);
            const name = edit?.rename ?? column.name;
            return {
              id: column.name,
              name,
              dataType: edit?.dataType ?? column.dataType,
              primaryKey: newPrimary(s, t.name, name) ?? column.primaryKey,
              foreign: isForeign(t.name, column.name, name),
              mark: edit?.dropped ? "dropped" : edit ? "changed" : undefined,
            };
          }),
          ...fresh(t.name),
        ],
      };
    }),
    ...[...s.created.map(idOf), ...lost].map((table): Listed => ({
      id: table,
      name: nameOf(s, table),
      designed: true,
      others: 0,
      mark: newTable(s, table) ? "new" : "changed",
      misfit: misfit(table),
      columns: fresh(table),
    })),
  ];
  return { tables, keys };
}

/** newPrimary is whether a table's new primary key holds a column, or nothing where its key is as the database has it. */
function newPrimary(s: Staged, table: string, column: string): boolean | undefined {
  const c = s.changes.get(table);
  const key = c?.newConstraints.find((k) => k.kind === ConstraintKind.PRIMARY_KEY);
  if (key) {
    return key.columns.includes(column);
  }
  return [...(c?.droppedConstraints.values() ?? [])].includes(ConstraintKind.PRIMARY_KEY)
    ? false
    : undefined;
}

/** droppedKey is whether a key the database has goes: by name, or with its table. */
function droppedKey(s: Staged, k: DiagramForeignKey): boolean {
  return s.dropped.has(k.table) || s.changes.get(k.table)?.droppedConstraints.has(k.name) === true;
}

/** plainTypes are the other names of a type, by the one the database lists it under. */
const plainTypes: Record<string, string> = {
  bigserial: "bigint",
  bool: "boolean",
  dec: "decimal",
  float8: "double precision",
  int2: "smallint",
  int4: "integer",
  int8: "bigint",
  int: "integer",
  numeric: "decimal",
  serial: "integer",
  smallserial: "smallint",
  timestamptz: "timestamp with time zone",
  varchar: "character varying",
  varchar2: "character varying",
};

/** plainType is a type without its size or how its value is made, so a key's ends can be held to each other. */
function plainType(type: string): string {
  const name = type
    .toLowerCase()
    .replace(/\(.*?\)/g, "")
    .replace(/\s+(generated|identity|auto_increment|not null|default)\b.*$/, "")
    .replace(/\s+/g, " ")
    .trim();
  return plainTypes[name] ?? name;
}

/** typesDiffer is whether a key's column and the one it references are of types the database may not join. */
export function typesDiffer(a: string, b: string): boolean {
  return a.trim() !== "" && b.trim() !== "" && plainType(a) !== plainType(b);
}

/** nameError says why a table or a column cannot have a name, or nothing: what holds the name is said. */
export function nameError(
  name: string,
  taken: readonly string[],
  of: string,
  noun: string,
): string {
  if (name.trim() === "") {
    return `A ${noun} needs a name.`;
  }
  return taken.includes(name.trim()) ? `${of} already has a ${noun} named ${name.trim()}.` : "";
}

/** freeName is a name not taken: base, else base with the first number that frees it. */
export function freeName(base: string, taken: ReadonlySet<string>): string {
  let name = base;
  for (let n = 2; taken.has(name); n++) {
    name = `${base}_${n}`;
  }
  return name;
}
