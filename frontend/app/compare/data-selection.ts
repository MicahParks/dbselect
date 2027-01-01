import type { MessageInitShape } from "@bufbuild/protobuf";

import {
  DataDifferenceKind,
  type DataTable,
  type DataTableResult,
  type DataTableSelectionSchema,
} from "~/gen/dbselect/v1/data_compare_pb";
import { countOf, listOf } from "~/lib/text";
import type { Run } from "./data-run";

/** Kind is what a sync does to the target's row: it inserts one only the source has, updates one that differs, or deletes one only the target has. */
export type Kind = "insert" | "update" | "delete";

export const KINDS: readonly Kind[] = ["insert", "update", "delete"];

/** Listed is what rows are listed of: a kind, or what a compare with a file sets aside, which no sync writes. */
export type Listed = Kind | "repeated" | "skipped";

export const LISTED: readonly Listed[] = [...KINDS, "repeated", "skipped"];

const kinds: Record<Listed, DataDifferenceKind> = {
  insert: DataDifferenceKind.INSERT,
  update: DataDifferenceKind.UPDATE,
  delete: DataDifferenceKind.DELETE,
  repeated: DataDifferenceKind.REPEATED,
  skipped: DataDifferenceKind.NOT_COMPARED,
};

export function kindOf(kind: Listed): DataDifferenceKind {
  return kinds[kind];
}

/** kindNamed is the kind a refusal or a difference names; an update where it names none. */
export function kindNamed(kind: DataDifferenceKind): Kind {
  return KINDS.find((k) => kinds[k] === kind) ?? "update";
}

/** countOfKind is how many of a table's rows are of one kind: exact, and often more than are listed. */
export function countOfKind(result: DataTableResult | undefined, kind: Listed): number {
  if (!result) {
    return 0;
  }
  return Number(
    {
      insert: result.inserts,
      update: result.updates,
      delete: result.deletes,
      repeated: result.repeatedKeys,
      skipped: result.notCompared,
    }[kind],
  );
}

/**
 * Pick is what is checked of one kind of a table: every row but those named, or only those named. A row beyond
 * those listed is checked with all of them or not at all.
 */
export interface Pick {
  all: boolean;
  rows: readonly string[];
}

export type TablePick = Readonly<Record<Kind, Pick>>;

/** Selection is what the customer has checked, by a table's place in the compare: the rest is as it starts. */
export type Selection = Readonly<Record<number, TablePick>>;

const ALL: Pick = { all: true, rows: [] };
const NONE: Pick = { all: false, rows: [] };

/** START is a table as it starts: its inserts and updates checked, its deletes never. */
const START: TablePick = { insert: ALL, update: ALL, delete: NONE };

export function pickOf(selection: Selection, table: number): TablePick {
  return selection[table] ?? START;
}

/** withheld leaves nothing checked of a table whose file does not prove which row each of its own is. */
export function withheld(selection: Selection, run: Run): Selection {
  const tables = run.results.flatMap((r, i) => (r?.unproven && !selection[i] ? [i] : []));
  return tables.length === 0 ? selection : setTables(selection, tables, false);
}

/**
 * unsyncable says why a kind of a table's rows cannot be written to the target, or "" where it can: nothing can
 * be checked of it then.
 */
export function unsyncable(
  table: DataTable | undefined,
  kind: Kind,
  result?: DataTableResult,
): string {
  if (!table) {
    return "";
  }
  return (
    table.noSyncReason ||
    (result?.noSyncReason ?? "") ||
    (kind === "insert" ? table.noInsertReason : "")
  );
}

/** checkedOf is how many rows of a kind are checked. */
export function checkedOf(pick: Pick, count: number): number {
  return pick.all ? count - pick.rows.length : pick.rows.length;
}

/** Ticked is what a box over several rows shows. */
export type Ticked = "all" | "some" | "none" | "off";

function tickedOf(checked: number, count: number): Ticked {
  if (count === 0) {
    return "off";
  }
  return checked === 0 ? "none" : checked === count ? "all" : "some";
}

/** counts are a table's rows of each kind that can be synced. */
function counts(table: DataTable | undefined, result: DataTableResult | undefined) {
  return KINDS.map((kind) => ({
    kind,
    count: unsyncable(table, kind, result) === "" ? countOfKind(result, kind) : 0,
  }));
}

/** kindTicked is a kind's box: off where the table has no row of the kind, or none that can be synced. */
export function kindTicked(selection: Selection, run: Run, table: number, kind: Kind): Ticked {
  const count = counts(run.tables[table], run.results[table]).find((c) => c.kind === kind)!.count;
  return tickedOf(checkedOf(pickOf(selection, table)[kind], count), count);
}

/** tableTicked is a table's box over its three kinds. */
export function tableTicked(selection: Selection, run: Run, table: number): Ticked {
  const pick = pickOf(selection, table);
  const each = counts(run.tables[table], run.results[table]);
  return tickedOf(
    each.reduce((sum, { kind, count }) => sum + checkedOf(pick[kind], count), 0),
    each.reduce((sum, { count }) => sum + count, 0),
  );
}

/** rowChecked reports whether a listed row's box is ticked. */
export function rowChecked(pick: Pick, id: string): boolean {
  return pick.rows.includes(id) !== pick.all;
}

/** setKind checks every row of a kind of a table, or none. */
export function setKind(selection: Selection, table: number, kind: Kind, on: boolean): Selection {
  return { ...selection, [table]: { ...pickOf(selection, table), [kind]: on ? ALL : NONE } };
}

/** toggleRow turns one listed row's box. A kind whose every row is named is every row, or none. */
export function toggleRow(
  selection: Selection,
  table: number,
  kind: Kind,
  id: string,
  count: number,
): Selection {
  const pick = pickOf(selection, table)[kind];
  const rows = pick.rows.includes(id) ? pick.rows.filter((r) => r !== id) : [...pick.rows, id];
  const next: Pick = rows.length === count ? (pick.all ? NONE : ALL) : { all: pick.all, rows };
  return { ...selection, [table]: { ...pickOf(selection, table), [kind]: next } };
}

/**
 * setTables checks the tables listed, or unchecks them. Checked without `deletes`, their deletes are left as
 * they are: checking everything never checks a delete.
 */
export function setTables(
  selection: Selection,
  tables: readonly number[],
  on: boolean,
  deletes = false,
): Selection {
  const next = { ...selection };
  for (const table of tables) {
    const pick = pickOf(selection, table);
    next[table] = on
      ? { insert: ALL, update: ALL, delete: deletes ? ALL : pick.delete }
      : { insert: NONE, update: NONE, delete: NONE };
  }
  return next;
}

/** Checked is what the checked rows come to. */
export interface Checked {
  insert: number;
  update: number;
  delete: number;
  /** tables are the places of the tables with a row checked, and deleteTables of those with a delete checked. */
  tables: number[];
  deleteTables: number[];
}

/** rowsOf is how many rows are checked in all. */
export function rowsOf(checked: Checked): number {
  return checked.insert + checked.update + checked.delete;
}

/** checkedWords says what is checked by kind: "2 inserts, 1 update, and 3 deletes". */
export function checkedWords(checked: Checked): string {
  return listOf(
    KINDS.filter((kind) => checked[kind] > 0).map((kind) => countOf(checked[kind], kind)),
  );
}

/** checkedIn counts what is checked of a compare's tables. */
export function checkedIn(selection: Selection, run: Run): Checked {
  const out: Checked = { insert: 0, update: 0, delete: 0, tables: [], deleteTables: [] };
  run.results.forEach((result, table) => {
    if (!result || result.error !== "") {
      return;
    }
    const pick = pickOf(selection, table);
    let rows = 0;
    for (const { kind, count } of counts(run.tables[table], result)) {
      const n = checkedOf(pick[kind], count);
      out[kind] += n;
      rows += n;
      if (kind === "delete" && n > 0) {
        out.deleteTables.push(table);
      }
    }
    if (rows > 0) {
      out.tables.push(table);
    }
  });
  return out;
}

/**
 * selectionsOf is what a sync is sent: for each table with a row checked, what is checked of each kind, and how
 * many rows that is as they are counted here.
 */
export function selectionsOf(
  selection: Selection,
  run: Run,
): MessageInitShape<typeof DataTableSelectionSchema>[] {
  return checkedIn(selection, run).tables.map((table) => {
    const pick = pickOf(selection, table);
    return {
      table,
      kinds: counts(run.tables[table], run.results[table])
        .map(({ kind, count }) => ({
          kind: kinds[kind],
          all: pick[kind].all,
          ids: [...pick[kind].rows],
          rows: BigInt(checkedOf(pick[kind], count)),
        }))
        .filter(({ rows }) => rows > 0n),
    };
  });
}
