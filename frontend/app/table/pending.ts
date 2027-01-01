import { type StagedRow, StagedKind } from "~/gen/dbselect/v1/dbselect_service_pb";
import { field, markRow, rowState, type GridRow } from "~/grid/cells";
import { TableStore, withEntry } from "./store";

interface KeyCell {
  text: string;
  isNull: boolean;
}

/** Key is a row's row key as the database sent it: the columns it was read from, and their cells. */
export interface Key {
  columns: readonly string[];
  cells: readonly KeyCell[];
}

/** Value is a cell: text, null for NULL, and undefined for a field removed from its document. */
export type Value = string | null | undefined;

/** Values are cells by column. */
type Values = ReadonlyMap<string, Value>;

/**
 * Undone is the row of an earlier commit that a change puts back. The server holds the old values and writes them
 * as they were read: values are what they look like here, which tells one the customer has set since.
 */
interface Undone {
  undoId: string;
  row: number;
  key: Key;
  values: Values;
}

interface PendingUpdate {
  key: Key;
  /** cells holds the new value of each changed column, by name. */
  cells: Values;
  undone?: Undone;
}

interface PendingDelete extends Key {
  undone?: Undone;
}

interface PendingInsert {
  id: number;
  /** values holds the columns the row sets; the rest take their defaults. */
  values: Values;
  undone?: Undone;
}

/** PendingChanges is one table's edits that are not committed. It is never changed: a new edit makes a new one. */
export interface PendingChanges {
  updates: ReadonlyMap<string, PendingUpdate>;
  deletes: ReadonlyMap<string, PendingDelete>;
  inserts: readonly PendingInsert[];
}

const NONE: PendingChanges = { updates: new Map(), deletes: new Map(), inserts: [] };

export function keyId(key: Key): string {
  return JSON.stringify([key.columns, key.cells.map((c) => (c.isNull ? null : c.text))]);
}

/** keyOf is the key a stored row was read with, or undefined where it came without one. */
export function keyOf(row: GridRow): Key | undefined {
  if (rowKeyId(row) === "") {
    return undefined;
  }
  const [columns, cells] = JSON.parse(rowKeyId(row)) as [string[], (string | null)[]];
  return { columns, cells: cells.map((text) => ({ text: text ?? "", isNull: text === null })) };
}

/** movedKey is the key columns of a pending change that are not the table's row key now, which finds no row by them. */
export function movedKey(
  c: PendingChanges,
  rowKey: readonly string[],
): readonly string[] | undefined {
  const keys = [...c.deletes.values(), ...[...c.updates.values()].map((u) => u.key)];
  return keys.find((k) => k.columns.join("\n") !== rowKey.join("\n"))?.columns;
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
  /** own are the cells of a change that are the customer's, not an undo's. */
  const own = (values: Values, undone?: Undone): Values =>
    new Map([...values].filter(([column, value]) => !restores(undone, column, value)));
  const undoes: { undoId: string; row: number; columns: string[] }[] = [];
  const keyed = ({ columns, cells }: Key) => ({ columns: [...columns], cells: [...cells] });
  const updates: { key: ReturnType<typeof keyed>; changes: ReturnType<typeof changes> }[] = [];
  for (const d of c.deletes.values()) {
    if (d.undone) {
      undoes.push({ undoId: d.undone.undoId, row: d.undone.row, columns: [] });
    }
  }
  for (const u of c.updates.values()) {
    const columns = [...u.cells].filter(([k, v]) => restores(u.undone, k, v)).map(([k]) => k);
    if (u.undone && columns.length > 0) {
      undoes.push({ undoId: u.undone.undoId, row: u.undone.row, columns });
    }
    const rest = own(u.cells, u.undone);
    if (rest.size > 0) {
      updates.push({ key: keyed(u.key), changes: changes(rest) });
    }
  }
  for (const i of c.inserts) {
    if (i.undone) {
      undoes.push({ undoId: i.undone.undoId, row: i.undone.row, columns: [] });
      const rest = own(i.values, i.undone);
      if (rest.size > 0) {
        updates.push({ key: keyed(i.undone.key), changes: changes(rest) });
      }
    }
  }
  return {
    deletes: [...c.deletes.values()].filter((d) => !d.undone).map(keyed),
    updates,
    inserts: c.inserts.filter((i) => !i.undone).map((i) => ({ values: changes(i.values) })),
    undoes,
  };
}

function restores(undone: Undone | undefined, column: string, value: Value): boolean {
  return undone !== undefined && undone.values.has(column) && undone.values.get(column) === value;
}

/** undoneIds are the earlier commits that pending changes put rows of back. */
export function undoneIds(c: PendingChanges): Set<string> {
  const all = [...c.deletes.values(), ...c.updates.values(), ...c.inserts];
  return new Set(all.flatMap((change) => (change.undone ? [change.undone.undoId] : [])));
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
  private sending = new Map<string, PendingChanges>();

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

  /**
   * setInsertCell sets one column of a new row; undefined leaves it to its default, or in a row that an undo puts back
   * to its old value.
   */
  setInsertCell(table: string, id: number, column: string, value: string | null | undefined) {
    const c = this.changes(table);
    const inserts = c.inserts.map((i) =>
      i.id === id
        ? {
            ...i,
            values: withEntry(
              i.values,
              column,
              value === undefined ? i.undone?.values.get(column) : value,
            ),
          }
        : i,
    );
    this.put(table, { ...c, inserts });
  }

  /**
   * stageUndo adds the changes that put an earlier commit's rows back, and returns the keys of the rows it leaves out,
   * since each has a change pending already.
   */
  stageUndo(table: string, undoId: string, rows: readonly StagedRow[]): Key[] {
    const c = this.changes(table);
    const updates = new Map(c.updates);
    const deletes = new Map(c.deletes);
    const inserts = [...c.inserts];
    const left: Key[] = [];
    for (const staged of rows) {
      const key: Key = {
        columns: staged.key?.columns ?? [],
        cells: (staged.key?.cells ?? []).map((k) => ({ text: k.text, isNull: k.isNull })),
      };
      const values = new Map(
        staged.values.map((v) => [v.column, v.value?.isNull ? null : (v.value?.text ?? null)]),
      );
      const id = keyId(key);
      const undone: Undone = { undoId, row: staged.row, key, values };
      if (staged.kind === StagedKind.INSERT) {
        if (inserts.some((i) => i.undone && keyId(i.undone.key) === id)) {
          left.push(key);
          continue;
        }
        this.lastInsert += 1;
        inserts.push({ id: this.lastInsert, values, undone });
      } else if (updates.has(id) || deletes.has(id)) {
        left.push(key);
      } else if (staged.kind === StagedKind.UPDATE) {
        updates.set(id, { key, cells: values, undone });
      } else {
        deletes.set(id, { ...key, undone });
      }
    }
    if (left.length < rows.length) {
      this.put(table, { updates, deletes, inserts });
    }
    return left;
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

  /** sent are the changes of a table that are on their way to the database: their rows take no other until it answers. */
  sent(table: string): PendingChanges {
    return this.sending.get(table) ?? NONE;
  }

  /** send holds a table's changes as sent while work commits them. */
  async send<T>(table: string, changes: PendingChanges, work: () => Promise<T>): Promise<T> {
    this.sending.set(table, changes);
    this.put(table, this.changes(table));
    try {
      return await work();
    } finally {
      this.sending.delete(table);
      this.put(table, this.changes(table));
    }
  }

  /** committed takes out the changes a commit sent: what was staged on other rows as it ran still waits. */
  committed(table: string, sent: PendingChanges) {
    const c = this.changes(table);
    const ids = new Set(sent.inserts.map((i) => i.id));
    this.put(table, {
      updates: new Map([...c.updates].filter(([id]) => !sent.updates.has(id))),
      deletes: new Map([...c.deletes].filter(([id]) => !sent.deletes.has(id))),
      inserts: c.inserts.filter((i) => !ids.has(i.id)),
    });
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
    const undone = c.updates.get(id)?.undone;
    const update = cells.size === 0 ? undefined : { key, cells, ...(undone && { undone }) };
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

/** isSent reports whether a row's change is among those on their way to the database. */
export function isSent(sent: PendingChanges, row: GridRow): boolean {
  if (rowState(row) === "inserted") {
    return sent.inserts.some((i) => i.id === insertId(row));
  }
  const id = rowKeyId(row);
  return sent.updates.has(id) || sent.deletes.has(id);
}

/**
 * overlay draws a table's pending changes over a page of its rows: the new rows first, then the stored rows with
 * their edited cells replaced, the deleted ones kept and marked. A new row's index is its insert's id, negated.
 */
export function overlay(rows: GridRow[], columns: string[], changes: PendingChanges): GridRow[] {
  const index = new Map(columns.map((name, i) => [name, i]));
  const inserted = changes.inserts.map((insert) => {
    const row: GridRow = { __i: -insert.id, __id: `new ${insert.id}` };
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
    const id = rowKeyId(row);
    const out: GridRow = { ...row };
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
