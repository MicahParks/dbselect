import type { MessageInitShape } from "@bufbuild/protobuf";

import { type ColumnDetails, ConstraintKind } from "~/gen/dbselect/v1/catalog_pb";
import type { TableChangeSchema } from "~/gen/dbselect/v1/table_change_pb";
import { TableStore, withEntry } from "./store";

/** ColumnEdit is what changes of a column the table has: the parts that are set. */
interface ColumnEdit {
  rename?: string;
  dataType?: string;
  nullable?: boolean;
  defaultValue?: string;
  /** comment is its new comment; empty drops it. */
  comment?: string;
  dropped?: boolean;
}

export interface ColumnSpec {
  name: string;
  dataType: string;
  nullable: boolean;
  defaultValue: string;
}

/** StoredColumn is a column the table has, as the column drawer edits it: with its comment. */
export interface StoredColumn extends ColumnSpec {
  comment: string;
}

/** storedColumn is a column the table has, as it is edited. */
export function storedColumn(c: ColumnDetails): StoredColumn {
  return {
    name: c.name,
    dataType: c.dataType,
    nullable: c.nullable,
    defaultValue: c.defaultValue,
    comment: c.comment,
  };
}

export interface ConstraintSpec {
  name: string;
  kind: ConstraintKind;
  columns: string[];
  referencedSchema: string;
  referencedTable: string;
  referencedColumns: string[];
  onDelete: string;
  check: string;
}

export interface IndexSpec {
  name: string;
  columns: string[];
  unique: boolean;
}

/** TriggerEdit is what changes of a trigger the table has: its statement, whether it is enabled, its drop. */
interface TriggerEdit {
  definition?: string;
  enabled?: boolean;
  /** staysOff is a disabled trigger whose statement changes: one made again is enabled. */
  staysOff?: boolean;
  dropped?: boolean;
}

/** SequenceEdit is what changes of a sequence: the settings that are set, numbers as decimal text. */
export interface SequenceEdit {
  increment?: string;
  minValue?: string;
  maxValue?: string;
  cache?: string;
  cycle?: boolean;
  restartWith?: string;
}

/** Added is something new, with an id to find it again before it has a name the database knows. */
export type Added<T> = T & { id: number };

/**
 * StructureChanges is one table's, view's, or sequence's pending changes to its structure. It is never altered: a
 * change makes a new one.
 */
export interface StructureChanges {
  /** columns holds the edits of the table's own columns, by their names as the table has them. */
  columns: ReadonlyMap<string, ColumnEdit>;
  newColumns: readonly Added<ColumnSpec>[];
  droppedConstraints: ReadonlyMap<string, ConstraintKind>;
  newConstraints: readonly Added<ConstraintSpec>[];
  droppedIndexes: ReadonlySet<string>;
  newIndexes: readonly Added<IndexSpec>[];
  /** rename is the table's new name, or empty. */
  rename: string;
  /** comment is the relation's new comment, empty to drop it, or null for no change. */
  comment: string | null;
  /** viewQuery is a view's new query, or null for no change. */
  viewQuery: string | null;
  /** triggers holds the edits of the table's own triggers, by their names. */
  triggers: ReadonlyMap<string, TriggerEdit>;
  newTriggers: readonly Added<{ definition: string }>[];
  /** sequence is a sequence's pending settings, where the object is a sequence, or null. */
  sequence: SequenceEdit | null;
}

/** unchanged is a table with nothing pending to its structure. */
export const unchanged: StructureChanges = {
  columns: new Map(),
  newColumns: [],
  droppedConstraints: new Map(),
  newConstraints: [],
  droppedIndexes: new Set(),
  newIndexes: [],
  rename: "",
  comment: null,
  viewQuery: null,
  triggers: new Map(),
  newTriggers: [],
  sequence: null,
};

export function structureCount(c: StructureChanges): number {
  return (
    c.columns.size +
    c.newColumns.length +
    c.droppedConstraints.size +
    c.newConstraints.length +
    c.droppedIndexes.size +
    c.newIndexes.length +
    (c.rename === "" ? 0 : 1) +
    (c.comment === null ? 0 : 1) +
    (c.viewQuery === null ? 0 : 1) +
    c.triggers.size +
    c.newTriggers.length +
    (c.sequence === null ? 0 : 1)
  );
}

/** structureDrops names what the changes drop, which cannot be taken back once applied. */
export function structureDrops(c: StructureChanges): string[] {
  return [
    ...[...c.columns].filter(([, edit]) => edit.dropped).map(([name]) => `column ${name}`),
    ...[...c.droppedConstraints.keys()].map((name) => `constraint ${name}`),
    ...[...c.droppedIndexes].map((name) => `index ${name}`),
    ...[...c.triggers].filter(([, edit]) => edit.dropped).map(([name]) => `trigger ${name}`),
  ];
}

/** columnNames is the table's columns as the changes leave them: the names a new key or index is given. */
export function columnNames(columns: string[], c: StructureChanges): string[] {
  return [
    ...columns.flatMap((name) => {
      const edit = c.columns.get(name);
      return edit?.dropped ? [] : [edit?.rename ?? name];
    }),
    ...c.newColumns.map((column) => column.name),
  ];
}

type Change = NonNullable<MessageInitShape<typeof TableChangeSchema>["change"]>;

/** PlannedChange is one change as AlterTable takes it, with the key that settles it once applied. */
interface PlannedChange {
  key: string;
  change: { change: Change };
}

/**
 * tableChanges orders the changes so each finds what it names: what is dropped goes first, a column is changed
 * under the name the table has for it and renamed after, and the keys and indexes that name columns as the
 * changes leave them are added after them. Triggers, which name columns too, follow, then a view's query and the
 * comments, a column's under the name the changes leave it. The table's own rename ends them, since the rest name
 * the table as it is.
 */
export function tableChanges(c: StructureChanges): PlannedChange[] {
  const planned: PlannedChange[] = [];
  const plan = (key: string, change: Change) => planned.push({ key, change: { change } });
  for (const [name, kind] of c.droppedConstraints) {
    plan(`drop-constraint:${name}`, { case: "dropConstraint", value: { name, kind } });
  }
  for (const name of c.droppedIndexes) {
    plan(`drop-index:${name}`, { case: "dropIndex", value: name });
  }
  for (const [name, edit] of c.triggers) {
    if (edit.dropped) {
      plan(`drop-trigger:${name}`, { case: "dropTrigger", value: name });
    }
  }
  for (const [name, edit] of c.columns) {
    if (edit.dropped) {
      plan(`drop-column:${name}`, { case: "dropColumn", value: name });
    }
  }
  for (const [name, edit] of c.columns) {
    const { rename: _, dropped, comment: __, ...parts } = edit;
    if (!dropped && Object.keys(parts).length > 0) {
      plan(`alter-column:${name}`, { case: "alterColumn", value: { name, ...parts } });
    }
  }
  for (const [name, edit] of c.columns) {
    if (!edit.dropped && edit.rename !== undefined) {
      plan(`rename-column:${name}`, {
        case: "renameColumn",
        value: { name, newName: edit.rename },
      });
    }
  }
  for (const { id, ...value } of c.newColumns) {
    plan(`add-column:${id}`, { case: "addColumn", value });
  }
  for (const { id, ...value } of c.newConstraints) {
    plan(`add-constraint:${id}`, { case: "addConstraint", value });
  }
  for (const { id, ...value } of c.newIndexes) {
    plan(`add-index:${id}`, { case: "addIndex", value });
  }
  for (const [name, edit] of c.triggers) {
    if (!edit.dropped && edit.definition !== undefined) {
      plan(`replace-trigger:${name}`, {
        case: "replaceTrigger",
        value: { name, definition: edit.definition },
      });
      if (edit.staysOff) {
        plan(`replace-trigger:${name}`, {
          case: "setTriggerEnabled",
          value: { name, enabled: false },
        });
      }
    }
  }
  for (const { id, definition } of c.newTriggers) {
    plan(`add-trigger:${id}`, { case: "addTrigger", value: definition });
  }
  for (const [name, edit] of c.triggers) {
    if (!edit.dropped && edit.enabled !== undefined) {
      plan(`enable-trigger:${name}`, {
        case: "setTriggerEnabled",
        value: { name, enabled: edit.enabled },
      });
    }
  }
  if (c.viewQuery !== null) {
    plan("view-query", { case: "setViewQuery", value: c.viewQuery });
  }
  if (c.comment !== null) {
    plan("comment", { case: "setComment", value: c.comment });
  }
  for (const [name, edit] of c.columns) {
    if (!edit.dropped && edit.comment !== undefined) {
      plan(`column-comment:${name}`, {
        case: "setColumnComment",
        value: { name: edit.rename ?? name, comment: edit.comment },
      });
    }
  }
  if (c.rename !== "") {
    plan("rename-table", { case: "renameTable", value: c.rename });
  }
  return planned;
}

/** replacesKeys reports changes that drop a key, a check, or an index, and add one. */
export function replacesKeys(c: StructureChanges): boolean {
  return (
    c.droppedConstraints.size + c.droppedIndexes.size > 0 &&
    c.newConstraints.length + c.newIndexes.length > 0
  );
}

/** replacesPrograms reports changes that give a trigger another statement, or a view another query. */
export function replacesPrograms(c: StructureChanges): boolean {
  return (
    c.viewQuery !== null ||
    [...c.triggers.values()].some((t) => !t.dropped && t.definition !== undefined)
  );
}

/** StructureStore holds one connection's pending structure changes by table, view, or sequence. */
export class StructureStore extends TableStore<StructureChanges> {
  private lastId = 0;

  constructor() {
    super(unchanged, structureCount);
  }

  /** editColumn sets what changes of one of the table's columns. */
  editColumn(table: string, name: string, was: StoredColumn, now: StoredColumn) {
    this.setColumn(table, name, columnEdit(was, now));
  }

  dropColumn(table: string, name: string) {
    this.setColumn(table, name, { dropped: true });
  }

  /** restoreColumn takes back a column's edits and its drop. */
  restoreColumn(table: string, name: string) {
    this.setColumn(table, name, undefined);
  }

  addColumn(table: string, column: ColumnSpec) {
    const c = this.changes(table);
    this.put(table, { ...c, newColumns: [...c.newColumns, { ...column, id: this.nextId() }] });
  }

  updateNewColumn(table: string, id: number, column: ColumnSpec) {
    const c = this.changes(table);
    this.put(table, {
      ...c,
      newColumns: c.newColumns.map((old) => (old.id === id ? { ...column, id } : old)),
    });
  }

  dropConstraint(table: string, name: string, kind: ConstraintKind) {
    const c = this.changes(table);
    this.put(table, { ...c, droppedConstraints: new Map(c.droppedConstraints).set(name, kind) });
  }

  addConstraint(table: string, constraint: ConstraintSpec) {
    const c = this.changes(table);
    this.put(table, {
      ...c,
      newConstraints: [...c.newConstraints, { ...constraint, id: this.nextId() }],
    });
  }

  dropIndex(table: string, name: string) {
    const c = this.changes(table);
    this.put(table, { ...c, droppedIndexes: new Set(c.droppedIndexes).add(name) });
  }

  addIndex(table: string, index: IndexSpec) {
    const c = this.changes(table);
    this.put(table, { ...c, newIndexes: [...c.newIndexes, { ...index, id: this.nextId() }] });
  }

  /** renameTable sets the table's new name. Its own name, or none, takes the rename back. */
  renameTable(table: string, was: string, to: string) {
    this.put(table, { ...this.changes(table), rename: to === was ? "" : to });
  }

  /** setComment sets the relation's comment. Its own comment takes the change back. */
  setComment(table: string, was: string, now: string) {
    this.put(table, { ...this.changes(table), comment: now === was ? null : now });
  }

  /** setViewQuery sets a view's query. Its own query takes the change back. */
  setViewQuery(table: string, was: string, now: string) {
    this.put(table, {
      ...this.changes(table),
      viewQuery: now.trim() === was.trim() ? null : now,
    });
  }

  /** editTrigger sets what changes of a trigger the table has; a part given back as it is, is no change. */
  editTrigger(
    table: string,
    name: string,
    was: { definition: string; enabled: boolean },
    now: { definition: string; enabled: boolean },
  ) {
    const edit: TriggerEdit = {};
    if (now.definition.trim() !== was.definition.trim()) {
      edit.definition = now.definition;
      if (!was.enabled && !now.enabled) {
        edit.staysOff = true;
      }
    }
    if (now.enabled !== was.enabled) {
      edit.enabled = now.enabled;
    }
    this.setTrigger(table, name, Object.keys(edit).length === 0 ? undefined : edit);
  }

  dropTrigger(table: string, name: string) {
    this.setTrigger(table, name, { dropped: true });
  }

  /** restoreTrigger takes back a trigger's edits and its drop. */
  restoreTrigger(table: string, name: string) {
    this.setTrigger(table, name, undefined);
  }

  addTrigger(table: string, definition: string) {
    const c = this.changes(table);
    this.put(table, {
      ...c,
      newTriggers: [...c.newTriggers, { definition, id: this.nextId() }],
    });
  }

  updateNewTrigger(table: string, id: number, definition: string) {
    const c = this.changes(table);
    this.put(table, {
      ...c,
      newTriggers: c.newTriggers.map((old) => (old.id === id ? { definition, id } : old)),
    });
  }

  /**
   * editSequence sets a sequence's pending settings: those that differ from what it has, and a next value where
   * one is given.
   */
  editSequence(table: string, was: Required<SequenceEdit>, now: SequenceEdit) {
    const edit: SequenceEdit = {};
    for (const key of Object.keys(now) as (keyof SequenceEdit)[]) {
      const value = now[key];
      const changed = key === "restartWith" ? value !== "" : value !== was[key];
      if (value !== undefined && changed) {
        Object.assign(edit, { [key]: value });
      }
    }
    this.put(table, {
      ...this.changes(table),
      sequence: Object.keys(edit).length === 0 ? null : edit,
    });
  }

  /** settle takes one planned change out of what is pending: it is taken back. */
  settle(table: string, key: string) {
    this.put(table, settled(this.changes(table), key));
  }

  /** applied takes out what was sent and applied, and holds the rest under the table's name now, which may be another. */
  applied(table: string, sent: readonly PlannedChange[], to = table) {
    const rest = unsent(this.changes(table), sent);
    if (to !== table) {
      this.discard(table);
    }
    this.put(to, rest);
  }

  /** sequenceApplied takes out the settings that were sent and applied: one set again since still waits. */
  sequenceApplied(table: string, sent: SequenceEdit) {
    const c = this.changes(table);
    const rest = Object.entries(c.sequence ?? {}).filter(
      ([key, value]) => sent[key as keyof SequenceEdit] !== value,
    );
    this.put(table, { ...c, sequence: rest.length === 0 ? null : Object.fromEntries(rest) });
  }

  /** replace puts a table's changes in place of those it has, as a step of the ER diagram's leaves them. */
  replace(table: string, changes: StructureChanges) {
    this.put(table, changes);
  }

  /** nextId is an id for something new, which no other of the store has. */
  nextId(): number {
    this.lastId += 1;
    return this.lastId;
  }

  private setTrigger(table: string, name: string, edit: TriggerEdit | undefined) {
    const c = this.changes(table);
    this.put(table, { ...c, triggers: withEntry(c.triggers, name, edit) });
  }

  private setColumn(table: string, name: string, edit: ColumnEdit | undefined) {
    const c = this.changes(table);
    this.put(table, { ...c, columns: withEntry(c.columns, name, edit) });
  }
}

/** columnEdit is what changes of a column the table has: a part as the table has it is no change, and so is a name. */
export function columnEdit(was: StoredColumn, now: StoredColumn): ColumnEdit | undefined {
  const edit: ColumnEdit = {};
  if (now.name !== was.name) {
    edit.rename = now.name;
  }
  if (now.dataType !== was.dataType) {
    edit.dataType = now.dataType;
  }
  if (now.nullable !== was.nullable) {
    edit.nullable = now.nullable;
  }
  if (now.defaultValue !== was.defaultValue) {
    edit.defaultValue = now.defaultValue;
  }
  if (now.comment !== was.comment) {
    edit.comment = now.comment;
  }
  return Object.keys(edit).length === 0 ? undefined : edit;
}

/** settled is the changes without one of tableChanges' own, by its key. */
function settled(c: StructureChanges, key: string): StructureChanges {
  const [kind, name = ""] = splitKey(key);
  const column = (edit: ColumnEdit | undefined) => ({
    ...c,
    columns: withEntry(c.columns, name, edit),
  });
  const trigger = (edit: TriggerEdit | undefined) => ({
    ...c,
    triggers: withEntry(c.triggers, name, edit),
  });
  const fresh = <T extends { id: number }>(all: readonly T[]) => all.filter((n) => n.id !== +name);
  switch (kind) {
    case "drop-constraint":
      return { ...c, droppedConstraints: withEntry(c.droppedConstraints, name, undefined) };
    case "drop-index":
      return { ...c, droppedIndexes: new Set([...c.droppedIndexes].filter((n) => n !== name)) };
    case "drop-column":
      return column(undefined);
    case "alter-column":
      return column(without(c.columns.get(name), ["dataType", "nullable", "defaultValue"]));
    case "rename-column":
      return column(without(c.columns.get(name), ["rename"]));
    case "column-comment":
      return column(without(c.columns.get(name), ["comment"]));
    case "add-column":
      return { ...c, newColumns: fresh(c.newColumns) };
    case "add-constraint":
      return { ...c, newConstraints: fresh(c.newConstraints) };
    case "add-index":
      return { ...c, newIndexes: fresh(c.newIndexes) };
    case "drop-trigger":
      return trigger(undefined);
    case "replace-trigger":
      return trigger(without(c.triggers.get(name), ["definition", "staysOff"]));
    case "enable-trigger":
      return trigger(without(c.triggers.get(name), ["enabled"]));
    case "add-trigger":
      return { ...c, newTriggers: fresh(c.newTriggers) };
    case "view-query":
      return { ...c, viewQuery: null };
    case "comment":
      return { ...c, comment: null };
    case "rename-table":
      return { ...c, rename: "" };
    default:
      return c;
  }
}

/**
 * unsent is the changes without those of a plan that was applied. One staged while it ran, or staged again otherwise,
 * still waits, on a column by the name the plan gave it.
 */
export function unsent(c: StructureChanges, sent: readonly PlannedChange[]): StructureChanges {
  const now = new Map(tableChanges(c).map((p) => [p.key, JSON.stringify(p.change)]));
  let rest = c;
  for (const { key, change } of sent) {
    if (now.get(key) === JSON.stringify(change)) {
      rest = settled(rest, key);
    }
  }
  for (const { change } of sent) {
    if (change.change?.case === "renameColumn") {
      const { name = "", newName = "" } = change.change.value;
      const edit = rest.columns.get(name);
      if (edit) {
        const columns = withEntry(rest.columns, name, undefined);
        rest = { ...rest, columns: withEntry(columns, newName, edit) };
      }
    }
  }
  return rest;
}

/** without is an edit without some of its parts, or no edit where nothing is left. */
function without<T extends object>(edit: T | undefined, parts: (keyof T)[]): T | undefined {
  const rest = { ...edit } as T;
  for (const part of parts) {
    delete rest[part];
  }
  return Object.keys(rest).length === 0 ? undefined : rest;
}

function splitKey(key: string): [string, string?] {
  const at = key.indexOf(":");
  return at < 0 ? [key] : [key.slice(0, at), key.slice(at + 1)];
}
