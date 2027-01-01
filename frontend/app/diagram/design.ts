import type { MessageInitShape } from "@bufbuild/protobuf";

import { ConstraintKind, type RelationDetails } from "~/gen/dbselect/v1/catalog_pb";
import type { DiagramForeignKey } from "~/gen/dbselect/v1/diagram_pb";
import type { SchemaChangeSchema } from "~/gen/dbselect/v1/schema_compare_pb";
import { countOf } from "~/lib/text";
import { withEntry } from "~/table/store";
import {
  type Added,
  columnEdit,
  type ColumnSpec,
  type ConstraintSpec,
  type StoredColumn,
  structureCount,
  type StructureChanges,
  structureDrops,
  tableChanges,
  unchanged,
  unsent,
} from "~/table/structure";
import type { Point } from "./layout";

/** DesignedColumn is a column that isn't in the database yet. key is one of a new table's primary key. */
export interface DesignedColumn extends Added<ColumnSpec> {
  key: boolean;
}

export type DesignedKey = Added<ConstraintSpec>;

/** DesignedTable is a table that isn't in the database yet, and where the diagram draws it. */
export interface DesignedTable {
  id: number;
  name: string;
  columns: readonly DesignedColumn[];
  keys: readonly DesignedKey[];
  at: Point;
}

/**
 * Staged is what waits on a schema's tables: those to make, the changes to those it has, and those to drop. It is
 * never altered: each step makes a new one. A key names the table it references by the name the changes leave a new
 * one, and by the name the database has for any other, since renames of tables are applied last.
 */
export interface Staged {
  created: readonly DesignedTable[];
  /** changes holds the Structure tab's own pending changes, by the table's name. */
  changes: ReadonlyMap<string, StructureChanges>;
  dropped: ReadonlySet<string>;
}

export const unstaged: Staged = { created: [], changes: new Map(), dropped: new Set() };

/** idOf is a new table's id among the diagram's boxes, which no name a database holds is. */
export function idOf(table: { id: number }): string {
  return `\u0000${table.id}`;
}

export function newTable(s: Staged, id: string): DesignedTable | undefined {
  return s.created.find((t) => idOf(t) === id);
}

/** nameOf is a table's name as the changes leave it. */
export function nameOf(s: Staged, table: string): string {
  return newTable(s, table)?.name ?? (s.changes.get(table)?.rename || table);
}

/** referenceOf is the name a new key references a table by. */
function referenceOf(s: Staged, table: string): string {
  return newTable(s, table)?.name ?? table;
}

const changesOf = (s: Staged, table: string) => s.changes.get(table) ?? unchanged;

function withChanges(s: Staged, table: string, c: StructureChanges): Staged {
  const kept = structureCount(c) === 0 ? undefined : c;
  return { ...s, changes: withEntry(s.changes, table, kept) };
}

function withTable(
  s: Staged,
  table: string,
  made: (t: DesignedTable) => DesignedTable,
  live: (c: StructureChanges) => StructureChanges,
): Staged {
  return newTable(s, table)
    ? { ...s, created: s.created.map((t) => (idOf(t) === table ? made(t) : t)) }
    : withChanges(s, table, live(changesOf(s, table)));
}

/** newKeys are a table's keys and checks that aren't in the database yet. */
export function newKeys(s: Staged, table: string): readonly DesignedKey[] {
  return newTable(s, table)?.keys ?? changesOf(s, table).newConstraints;
}

/** newColumns are a table's columns that aren't in the database yet. */
export function newColumns(s: Staged, table: string): readonly DesignedColumn[] {
  return (
    newTable(s, table)?.columns ?? changesOf(s, table).newColumns.map((c) => ({ ...c, key: false }))
  );
}

/** withKeys passes every new key of every table through made, which leaves one out by returning nothing. */
function withKeys(
  s: Staged,
  made: (key: DesignedKey, table: string) => DesignedKey | undefined,
): Staged {
  const pass = (keys: readonly DesignedKey[], table: string) =>
    keys.flatMap((k) => made(k, table) ?? []);
  let next: Staged = {
    ...s,
    created: s.created.map((t) => ({ ...t, keys: pass(t.keys, idOf(t)) })),
  };
  for (const [table, c] of s.changes) {
    if (c.newConstraints.length > 0) {
      next = withChanges(next, table, { ...c, newConstraints: pass(c.newConstraints, table) });
    }
  }
  return next;
}

const references = (key: DesignedKey, schema: string, name: string) =>
  key.referencedSchema === schema && key.referencedTable === name;

const swapped = (list: readonly string[], was: string, now: string) =>
  list.map((name) => (name === was ? now : name));

export function addTable(s: Staged, table: DesignedTable): Staged {
  return { ...s, created: [...s.created, table] };
}

/** renameTable gives a table a name no other has. Its own name takes a rename back. */
export function renameTable(s: Staged, schema: string, table: string, name: string): Staged {
  const was = newTable(s, table)?.name;
  if (was === undefined) {
    return withChanges(s, table, {
      ...changesOf(s, table),
      rename: name === table ? "" : name,
    });
  }
  const next = withTable(
    s,
    table,
    (t) => ({ ...t, name }),
    (c) => c,
  );
  return withKeys(next, (k) => (references(k, schema, was) ? { ...k, referencedTable: name } : k));
}

/** removeTable takes back a table that isn't in the database yet, and the new keys that reference it. */
export function removeTable(s: Staged, schema: string, table: string): Staged {
  const name = newTable(s, table)?.name ?? "";
  const next = { ...s, created: s.created.filter((t) => idOf(t) !== table) };
  return withKeys(next, (k) => (references(k, schema, name) ? undefined : k));
}

/** Cascade is what goes with a table or a column that is dropped, by the names the database has for it. */
export interface Cascade {
  /** constraints are keys and checks, each by its table: the table's own that name the column, and others' keys to it. */
  constraints: { table: string; name: string; kind: ConstraintKind; columns: string[] }[];
  /** indexes are the table's own that name the column. */
  indexes: string[];
}

/** tableCascade is what goes with a table: the keys of other tables that reference it. */
export function tableCascade(table: string, keys: readonly DiagramForeignKey[]): Cascade {
  return {
    constraints: keys
      .filter((k) => k.referencedSchema === "" && k.referencedTable === table && k.table !== table)
      .map(foreignKey),
    indexes: [],
  };
}

const foreignKey = (k: DiagramForeignKey) => ({
  table: k.table,
  name: k.name,
  kind: ConstraintKind.FOREIGN_KEY,
  columns: k.columns,
});

/** columnCascade is what goes with a column: its table's keys and indexes that name it, and the keys to it. */
export function columnCascade(
  relation: RelationDetails,
  column: string,
  keys: readonly DiagramForeignKey[],
): Cascade {
  const own = relation.constraints.filter((c) => c.name !== "" && c.columns.includes(column));
  const table = relation.name;
  return {
    constraints: [
      ...own.map(({ name, kind, columns }) => ({ table, name, kind, columns })),
      ...keys
        .filter(
          (k) =>
            k.referencedSchema === "" &&
            k.referencedTable === table &&
            k.table !== table &&
            k.referencedColumns.includes(column),
        )
        .map(foreignKey),
    ],
    indexes: relation.indexes
      .filter(
        (i) => [...i.columns, ...i.include].includes(column) && !own.some((c) => c.name === i.name),
      )
      .map((i) => i.name),
  };
}

function withCascade(s: Staged, table: string, cascade: Cascade): Staged {
  let next = s;
  for (const { table: holder, name, kind } of cascade.constraints) {
    if (!s.dropped.has(holder)) {
      next = dropKey(next, holder, name, kind);
    }
  }
  if (cascade.indexes.length > 0) {
    const c = changesOf(next, table);
    next = withChanges(next, table, {
      ...c,
      droppedIndexes: new Set([...c.droppedIndexes, ...cascade.indexes]),
    });
  }
  return next;
}

/** withoutCascade takes back what was dropped with a table or a column that stays. */
function withoutCascade(s: Staged, table: string, cascade: Cascade): Staged {
  let next = s;
  for (const { table: holder, name, columns } of cascade.constraints) {
    // A key that names another dropped column goes with that one still.
    const held = changesOf(next, holder).columns;
    if (!columns.some((c) => held.get(c)?.dropped)) {
      next = keepKey(next, holder, name);
    }
  }
  const c = changesOf(next, table);
  const droppedIndexes = new Set([...c.droppedIndexes].filter((i) => !cascade.indexes.includes(i)));
  return withChanges(next, table, { ...c, droppedIndexes });
}

/**
 * dropTable drops a table the database has: what was staged on it goes, and so do the keys that reference it, each
 * dropped by name on its own table.
 */
export function dropTable(s: Staged, schema: string, table: string, cascade: Cascade): Staged {
  const next = {
    ...s,
    changes: withEntry(s.changes, table, undefined),
    dropped: new Set([...s.dropped, table]),
  };
  return withCascade(
    withKeys(next, (k) => (references(k, schema, table) ? undefined : k)),
    table,
    cascade,
  );
}

export function keepTable(s: Staged, table: string, cascade: Cascade): Staged {
  const dropped = new Set([...s.dropped].filter((name) => name !== table));
  return withoutCascade({ ...s, dropped }, table, cascade);
}

export function addColumn(s: Staged, table: string, { key, ...column }: DesignedColumn): Staged {
  return withTable(
    s,
    table,
    (t) => ({ ...t, columns: [...t.columns, { ...column, key }] }),
    (c) => ({ ...c, newColumns: [...c.newColumns, column] }),
  );
}

/** renamed carries a column's new name to the new keys that name it: its table's own, and those that reference it. */
function renamed(s: Staged, schema: string, table: string, was: string, now: string): Staged {
  if (was === now) {
    return s;
  }
  const name = referenceOf(s, table);
  return withKeys(s, (k, holder) => {
    const columns = holder === table ? swapped(k.columns, was, now) : k.columns;
    const referencedColumns = references(k, schema, name)
      ? swapped(k.referencedColumns, was, now)
      : k.referencedColumns;
    return { ...k, columns, referencedColumns };
  });
}

/** editNewColumn changes a column that isn't in the database yet. */
export function editNewColumn(
  s: Staged,
  schema: string,
  table: string,
  id: number,
  patch: Partial<Omit<DesignedColumn, "id">>,
): Staged {
  const was = newColumns(s, table).find((c) => c.id === id);
  if (!was) {
    return s;
  }
  const { key: _, ...live } = patch;
  const next = withTable(
    s,
    table,
    (t) => ({ ...t, columns: t.columns.map((c) => (c.id === id ? { ...c, ...patch } : c)) }),
    (c) => ({ ...c, newColumns: c.newColumns.map((n) => (n.id === id ? { ...n, ...live } : n)) }),
  );
  return renamed(next, schema, table, was.name, patch.name ?? was.name);
}

/** removeNewColumn takes back a column that isn't in the database yet, and the new keys that name it. */
export function removeNewColumn(s: Staged, schema: string, table: string, id: number): Staged {
  const was = newColumns(s, table).find((c) => c.id === id);
  if (!was) {
    return s;
  }
  const next = withTable(
    s,
    table,
    (t) => ({ ...t, columns: t.columns.filter((c) => c.id !== id) }),
    (c) => ({ ...c, newColumns: c.newColumns.filter((n) => n.id !== id) }),
  );
  return withoutKeysOn(next, schema, table, was.name);
}

function withoutKeysOn(s: Staged, schema: string, table: string, column: string): Staged {
  const name = referenceOf(s, table);
  return withKeys(s, (k, holder) =>
    (holder === table && k.columns.includes(column)) ||
    (references(k, schema, name) && k.referencedColumns.includes(column))
      ? undefined
      : k,
  );
}

/** editColumn changes a column the database has. */
export function editColumn(
  s: Staged,
  schema: string,
  table: string,
  was: StoredColumn,
  now: StoredColumn,
): Staged {
  const c = changesOf(s, table);
  const left = c.columns.get(was.name)?.rename ?? was.name;
  const next = withChanges(s, table, {
    ...c,
    columns: withEntry(c.columns, was.name, columnEdit(was, now)),
    newIndexes: c.newIndexes.map((i) => ({ ...i, columns: swapped(i.columns, left, now.name) })),
  });
  return renamed(next, schema, table, left, now.name);
}

/** dropColumn drops a column the database has, and what cannot stay without it. */
export function dropColumn(
  s: Staged,
  schema: string,
  table: string,
  column: string,
  cascade: Cascade,
): Staged {
  const c = changesOf(s, table);
  const next = withoutKeysOn(s, schema, table, c.columns.get(column)?.rename ?? column);
  const dropped = withChanges(next, table, {
    ...changesOf(next, table),
    columns: withEntry(c.columns, column, { dropped: true }),
  });
  return withCascade(dropped, table, cascade);
}

export function keepColumn(s: Staged, table: string, column: string, cascade: Cascade): Staged {
  const c = changesOf(s, table);
  const next = withChanges(s, table, { ...c, columns: withEntry(c.columns, column, undefined) });
  return withoutCascade(next, table, cascade);
}

export function addKey(s: Staged, table: string, key: DesignedKey): Staged {
  return withTable(
    s,
    table,
    (t) => ({ ...t, keys: [...t.keys, key] }),
    (c) => ({ ...c, newConstraints: [...c.newConstraints, key] }),
  );
}

export function editKey(
  s: Staged,
  table: string,
  id: number,
  patch: Partial<ConstraintSpec>,
): Staged {
  return withKeys(s, (k, holder) => (holder === table && k.id === id ? { ...k, ...patch } : k));
}

export function removeKey(s: Staged, table: string, id: number): Staged {
  return withKeys(s, (k, holder) => (holder === table && k.id === id ? undefined : k));
}

export function dropKey(s: Staged, table: string, name: string, kind: ConstraintKind): Staged {
  const c = changesOf(s, table);
  return withChanges(s, table, {
    ...c,
    droppedConstraints: withEntry(c.droppedConstraints, name, kind),
  });
}

export function keepKey(s: Staged, table: string, name: string): Staged {
  const c = changesOf(s, table);
  return withChanges(s, table, {
    ...c,
    droppedConstraints: withEntry(c.droppedConstraints, name, undefined),
  });
}

/**
 * setPrimaryKey gives a table the database has a primary key of the columns named: its own back where they are its
 * own, and otherwise a new one in its place, under id.
 */
export function setPrimaryKey(
  s: Staged,
  relation: RelationDetails,
  columns: string[],
  id: number,
): Staged {
  const table = relation.name;
  const was = relation.constraints.find((c) => c.kind === ConstraintKind.PRIMARY_KEY);
  const c = changesOf(s, table);
  const others = c.newConstraints.filter((k) => k.kind !== ConstraintKind.PRIMARY_KEY);
  const held = (was?.columns ?? []).map((name) => c.columns.get(name)?.rename ?? name);
  if (held.length === columns.length && held.every((name) => columns.includes(name))) {
    const kept = withChanges(s, table, { ...c, newConstraints: others });
    return was ? keepKey(kept, table, was.name) : kept;
  }
  const key: DesignedKey = {
    id,
    name: "",
    kind: ConstraintKind.PRIMARY_KEY,
    columns,
    referencedSchema: "",
    referencedTable: "",
    referencedColumns: [],
    onDelete: "",
    check: "",
  };
  const next = withChanges(s, table, {
    ...c,
    newConstraints: columns.length === 0 ? others : [...others, key],
  });
  return was ? dropKey(next, table, was.name, was.kind) : next;
}

/** stagedCount is how many changes wait: a new table is one and each of its keys another. */
export function stagedCount(s: Staged): number {
  let n = s.dropped.size;
  for (const t of s.created) {
    n += 1 + t.keys.length;
  }
  for (const c of s.changes.values()) {
    n += structureCount(c);
  }
  return n;
}

/** stagedParts says what waits, beside its count. */
export function stagedParts(s: Staged): string {
  const all = [...s.changes.values()];
  const sum = (of: (c: StructureChanges) => number) => all.reduce((n, c) => n + of(c), 0);
  const kinds: [number, string, string?][] = [
    [s.created.length, "new table"],
    [s.dropped.size, "dropped table"],
    [sum((c) => c.columns.size + c.newColumns.length), "column"],
    [
      s.created.reduce((n, t) => n + t.keys.length, 0) +
        sum((c) => c.droppedConstraints.size + c.newConstraints.length),
      "key",
    ],
    [sum((c) => c.droppedIndexes.size + c.newIndexes.length), "index", "indexes"],
    [sum((c) => c.triggers.size + c.newTriggers.length), "trigger"],
    [sum((c) => (c.comment === null ? 0 : 1)), "comment"],
    [sum((c) => (c.rename === "" ? 0 : 1)), "new name"],
  ];
  return kinds
    .filter(([n]) => n > 0)
    .map(([n, one, many]) => (n > 1 && many ? `${n} ${many}` : countOf(n, one)))
    .join(" · ");
}

/** stagedDrops names what the changes drop, which cannot be taken back once applied. */
export function stagedDrops(s: Staged): string[] {
  return [
    ...[...s.dropped].map((name) => `table ${name}`),
    ...[...s.changes].flatMap(([table, c]) =>
      structureDrops(c).map((what) => `${what} of ${table}`),
    ),
  ];
}

/** Part is what one of the request's changes settles once it is applied. */
type Part =
  | { of: "table"; id: string }
  | { of: "key"; id: string; key: number }
  | { of: "change"; table: string; key: string }
  | { of: "drop"; table: string }
  | { of: "nothing" };

type SchemaChange = MessageInitShape<typeof SchemaChangeSchema>;

/**
 * inDropOrder orders the tables to drop so each goes after those that reference it. Keys that go round are cut:
 * dropped first, by name.
 */
function inDropOrder(
  dropped: ReadonlySet<string>,
  keys: readonly DiagramForeignKey[],
): { tables: string[]; cut: DiagramForeignKey[] } {
  const left = new Set(dropped);
  const between = keys.filter(
    (k) => k.referencedSchema === "" && k.table !== k.referencedTable && left.has(k.table),
  );
  const tables: string[] = [];
  const cut: DiagramForeignKey[] = [];
  const holding = (table: string) =>
    between.filter((k) => k.referencedTable === table && left.has(k.table) && !cut.includes(k));
  while (left.size > 0) {
    const [first = ""] = left;
    const next = [...left].find((table) => holding(table).length === 0) ?? first;
    cut.push(...holding(next));
    left.delete(next);
    tables.push(next);
  }
  return { tables, cut };
}

/**
 * planOf is the changes as ApplySchemaChanges takes them, and what each settles, in the order the server counts
 * them: a table's making and then each of its keys, each change of a table's, and each drop.
 */
export function planOf(
  s: Staged,
  keys: readonly DiagramForeignKey[],
): { changes: SchemaChange[]; parts: Part[] } {
  const changes: SchemaChange[] = [];
  const parts: Part[] = [];
  for (const t of s.created) {
    parts.push({ of: "table", id: idOf(t) });
    parts.push(...t.keys.map((k): Part => ({ of: "key", id: idOf(t), key: k.id })));
    changes.push({
      change: {
        case: "createTable",
        value: {
          name: t.name,
          table: {
            columns: t.columns.map(({ id: _, key: __, ...column }) => column),
            primaryKey: t.columns.filter((c) => c.key).map((c) => c.name),
          },
          then: t.keys.map(({ id: _, ...value }) => ({ change: { case: "addConstraint", value } })),
        },
      },
    });
  }
  for (const [table, c] of s.changes) {
    const planned = tableChanges(c);
    parts.push(...planned.map(({ key }): Part => ({ of: "change", table, key })));
    changes.push({
      change: {
        case: "alterTable",
        value: { name: table, changes: planned.map((p) => p.change) },
      },
    });
  }
  const { tables, cut } = inDropOrder(s.dropped, keys);
  for (const k of cut) {
    parts.push({ of: "nothing" });
    const value = { name: k.name, kind: ConstraintKind.FOREIGN_KEY };
    changes.push({
      change: {
        case: "alterTable",
        value: { name: k.table, changes: [{ change: { case: "dropConstraint", value } }] },
      },
    });
  }
  for (const table of tables) {
    parts.push({ of: "drop", table });
    changes.push({ change: { case: "dropTable", value: table } });
  }
  return { changes, parts };
}

/**
 * afterSent is what still waits once parts of a plan are applied, whose staged changes may have moved on since it was
 * sent: a table's change staged while it ran, or staged again otherwise, is not taken out.
 */
export function afterSent(now: Staged, sent: Staged, applied: readonly Part[]): Staged {
  const keys = new Map<string, Set<string>>();
  for (const part of applied) {
    if (part.of === "change") {
      keys.set(part.table, (keys.get(part.table) ?? new Set()).add(part.key));
    }
  }
  let next = withoutTables(now, applied);
  for (const [table, done] of keys) {
    const was = changesOf(sent, table);
    const rest = unsent(
      changesOf(next, table),
      tableChanges(was).filter((p) => done.has(p.key)),
    );
    next = done.has("rename-table")
      ? withChanges(withChanges(next, table, unchanged), was.rename, rest)
      : withChanges(next, table, rest);
  }
  return next;
}

/**
 * withoutTables is what still waits once a plan's tables are made and dropped. A new table that was made is one the
 * database has, so its keys that were not wait as changes to it.
 */
function withoutTables(s: Staged, applied: readonly Part[]): Staged {
  let next = s;
  for (const part of applied) {
    if (part.of === "key") {
      next = removeKey(next, part.id, part.key);
    } else if (part.of === "drop") {
      next = { ...next, dropped: new Set([...next.dropped].filter((t) => t !== part.table)) };
    }
  }
  for (const part of applied) {
    const made = part.of === "table" ? newTable(next, part.id) : undefined;
    if (made) {
      next = {
        ...next,
        created: next.created.filter((t) => t !== made),
      };
      next = withChanges(next, made.name, { ...unchanged, newConstraints: made.keys });
    }
  }
  return next;
}
