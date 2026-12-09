import { cellText, field, markRow, type GridRow } from "~/grid/cells";
import { TableStore, withEntry } from "./store";

interface KeyCell {
  text: string;
  isNull: boolean;
}

/** Key is a row's row key as the database sent it, in key column order. */
export interface Key {
  cells: KeyCell[];
}

/** Values are cells by column: text, null for NULL, and undefined for a field removed from its document. */
type Values = ReadonlyMap<string, string | null | undefined>;

interface PendingUpdate {
  key: Key;
  /** cells holds the new value of each changed column, by name. */
  cells: Values;
}

interface PendingInsert {
  id: number;
  /** values holds the columns the row sets; the rest take their defaults. */
  values: Values;
}

/** PendingChanges is one table's edits that are not committed. It is never changed: a new edit makes a new one. */
export interface PendingChanges {
  updates: ReadonlyMap<string, PendingUpdate>;
  deletes: ReadonlyMap<string, Key>;
  inserts: readonly PendingInsert[];
}

const NONE: PendingChanges = { updates: new Map(), deletes: new Map(), inserts: [] };

export function keyId(key: Key): string {
  return JSON.stringify(key.cells.map((c) => (c.isNull ? null : c.text)));
}

/** pendingCount is the number of statements a commit runs. */
export function pendingCount(c: PendingChanges): number {
  return c.updates.size + c.deletes.size + c.inserts.length;
}

/** commitRequest is the changes as CommitChanges takes them. */
export function commitRequest(c: PendingChanges) {
  const changes = (values: Values) =>
    [...values].map(([column, value]) => ({
      column,
      value:
        value === undefined
          ? { text: "", isNull: false, absent: true }
          : { text: value ?? "", isNull: value === null },
    }));
  return {
    deletes: [...c.deletes.values()],
    updates: [...c.updates.values()].map((u) => ({ key: u.key, changes: changes(u.cells) })),
    inserts: c.inserts.map((i) => ({ values: changes(i.values) })),
  };
}

/** PendingStep is one change as CommitChanges takes it alone: a stored row's, by its key's id, or a new row's. */
interface PendingStep {
  request: ReturnType<typeof commitRequest>;
  row?: string;
  insert?: number;
}

/**
 * pendingSteps are the changes one at a time, for an engine that holds no transaction for more, in the order a
 * commit of all of them runs: the deletes, the updates, then the inserts.
 */
export function pendingSteps(c: PendingChanges): PendingStep[] {
  const one = (part: Partial<PendingChanges>) => commitRequest({ ...NONE, ...part });
  return [
    ...[...c.deletes].map(([row, key]) => ({
      row,
      request: one({ deletes: new Map([[row, key]]) }),
    })),
    ...[...c.updates].map(([row, u]) => ({ row, request: one({ updates: new Map([[row, u]]) }) })),
    ...c.inserts.map((i) => ({ insert: i.id, request: one({ inserts: [i] }) })),
  ];
}

/** PendingStore holds one connection's pending row changes by table: they are the customer's data. */
export class PendingStore extends TableStore<PendingChanges> {
  private lastInsert = 0;

  constructor() {
    super(NONE, pendingCount);
  }

  /** setCell changes one cell of a stored row. Its original value takes the change back. */
  setCell(
    table: string,
    key: Key,
    column: string,
    value: string | null | undefined,
    original: string | null | undefined,
  ) {
    const id = keyId(key);
    const cells = new Map(this.changes(table).updates.get(id)?.cells);
    if (value === original) {
      cells.delete(column);
    } else {
      cells.set(column, value);
    }
    this.putCells(table, id, key, cells);
  }

  insert(table: string, values: Values) {
    const c = this.changes(table);
    this.lastInsert += 1;
    this.put(table, { ...c, inserts: [...c.inserts, { id: this.lastInsert, values }] });
  }

  /** setInsertCell sets one column of a new row; undefined leaves it to its default. */
  setInsertCell(table: string, id: number, column: string, value: string | null | undefined) {
    const c = this.changes(table);
    const inserts = c.inserts.map((i) =>
      i.id === id ? { id, values: withEntry(i.values, column, value) } : i,
    );
    this.put(table, { ...c, inserts });
  }

  removeInserts(table: string, ids: number[]) {
    const c = this.changes(table);
    this.put(table, { ...c, inserts: c.inserts.filter((i) => !ids.includes(i.id)) });
  }

  /** delete marks stored rows for deletion, which drops their edits. */
  delete(table: string, keys: Key[]) {
    const c = this.changes(table);
    const updates = new Map(c.updates);
    const deletes = new Map(c.deletes);
    for (const key of keys) {
      const id = keyId(key);
      updates.delete(id);
      deletes.set(id, key);
    }
    this.put(table, { ...c, updates, deletes });
  }

  /** revertCell takes back one cell's edit. */
  revertCell(table: string, id: string, column: string) {
    const update = this.changes(table).updates.get(id);
    if (!update) {
      return;
    }
    const cells = new Map(update.cells);
    cells.delete(column);
    this.putCells(table, id, update.key, cells);
  }

  /** revertRow takes back a stored row's edits and its deletion. */
  revertRow(table: string, id: string) {
    const c = this.changes(table);
    const updates = new Map(c.updates);
    const deletes = new Map(c.deletes);
    updates.delete(id);
    deletes.delete(id);
    this.put(table, { ...c, updates, deletes });
  }

  /** settle takes one step out of what is pending once it is committed. */
  settle(table: string, step: PendingStep) {
    if (step.insert !== undefined) {
      this.removeInserts(table, [step.insert]);
    } else if (step.row !== undefined) {
      this.revertRow(table, step.row);
    }
  }

  /** putCells sets a stored row's edited cells; none takes its update away. */
  private putCells(table: string, id: string, key: Key, cells: Values) {
    const c = this.changes(table);
    const update = cells.size === 0 ? undefined : { key, cells };
    this.put(table, { ...c, updates: withEntry(c.updates, id, update) });
  }
}

/** rowKeyId is the key of a stored row as it was read, whatever its cells show now. */
export function rowKeyId(row: GridRow): string {
  return String(row.__key ?? "");
}

/** insertId is the pending insert a row of the grid draws. */
export function insertId(row: GridRow): number {
  return -row.__i;
}

/**
 * keyIndexes is where each column of the row key is in a row: a column's own place, or for one that is not a column
 * (SQLite's row id), after the columns, in key order, as GetRows sends it.
 */
export function keyIndexes(columns: string[], rowKey: string[]): number[] {
  let extra = columns.length;
  return rowKey.map((name) => {
    const i = columns.indexOf(name);
    return i >= 0 ? i : extra++;
  });
}

export function rowKey(row: GridRow, keyColumns: number[]): Key {
  return {
    cells: keyColumns.map((i) => ({
      text: cellText(row, i) ?? "",
      isNull: cellText(row, i) === null,
    })),
  };
}

/**
 * overlay draws a table's pending changes over a page of its rows: the new rows first, then the stored rows with
 * their edited cells replaced, the deleted ones kept and marked. A new row's index is its insert's id, negated.
 */
export function overlay(
  rows: GridRow[],
  columns: string[],
  keyColumns: number[],
  changes: PendingChanges,
): GridRow[] {
  const index = new Map(columns.map((name, i) => [name, i]));
  const inserted = changes.inserts.map((insert) => {
    const row: GridRow = { __i: -insert.id };
    for (const [column, value] of insert.values) {
      const col = index.get(column);
      if (col !== undefined && value !== undefined) {
        row[field(col)] = value;
      }
    }
    markRow(
      row,
      "inserted",
      columns.flatMap((name, col) => (insert.values.has(name) ? [] : [col])),
    );
    return row;
  });
  const stored = rows.map((row) => {
    const id = keyId(rowKey(row, keyColumns));
    const out: GridRow = { ...row, __key: id };
    if (changes.deletes.has(id)) {
      markRow(out, "deleted");
      return out;
    }
    const update = changes.updates.get(id);
    if (!update) {
      return out;
    }
    const edited: number[] = [];
    for (const [column, value] of update.cells) {
      const col = index.get(column);
      if (col !== undefined) {
        if (value === undefined) {
          delete out[field(col)];
        } else {
          out[field(col)] = value;
        }
        edited.push(col);
      }
    }
    markRow(out, "edited", edited);
    return out;
  });
  return [...inserted, ...stored];
}
