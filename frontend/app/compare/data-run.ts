import { Code, ConnectError } from "@connectrpc/connect";

import {
  DataCascadesSchema,
  DataSyncRefusalSchema,
  type DataCascade,
  type DataReport,
  type DataScript,
  type DataSyncDone,
  type DataSyncRefusal,
  type DataTable,
  type DataTableResult,
} from "~/gen/dbselect/v1/data_compare_pb";
import type {
  CompareDataResponse,
  EditableExport,
  ExportForEditingResponse,
  SyncDataResponse,
  WriteDataReportResponse,
  WriteDataSyncResponse,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import { reducer, running, type Lifecycle } from "~/tools/lifecycle";
import type { Spec } from "./data-plan";
import { finds } from "./model";

/** Run is one compare of two schemas' rows, as its events have told it so far. */
export interface Run extends Lifecycle {
  /** specs are the pairs it was asked for, which comparing again asks for once more. */
  specs: readonly Spec[];
  /** compareId names it on the server, which holds it once it is done. */
  compareId: string;
  tables: readonly DataTable[];
  /** results are each table's, by its place in tables: nothing until the table is compared. */
  results: readonly (DataTableResult | undefined)[];
  /** reading is the table being read and how many rows of each side are. */
  reading?: { table: number; sourceRows: bigint; targetRows: bigint; done: number };
  /** readTime is when the rows were read, in milliseconds, which only a compare that finished says. */
  readTime?: number;
  /** notes say why a side's rows may not all be of one moment. */
  notes: readonly string[];
}

export const idleRun: Run = {
  phase: "idle",
  startTime: 0,
  endTime: 0,
  specs: [],
  compareId: "",
  tables: [],
  results: [],
  notes: [],
};

function toldRun(run: Run, events: readonly CompareDataResponse[]): Run {
  let next = run;
  for (const { event } of events) {
    switch (event.case) {
      case "started":
        next = {
          ...next,
          compareId: event.value.compareId,
          tables: event.value.tables,
          results: event.value.tables.map(() => undefined),
        };
        break;
      case "progress":
        next = { ...next, reading: event.value };
        break;
      case "result": {
        const results = [...next.results];
        results[event.value.table] = event.value;
        next = { ...next, results };
        break;
      }
      case "done": {
        const at = event.value.readTime;
        next = {
          ...next,
          reading: undefined,
          notes: event.value.notes,
          readTime: at ? Number(at.seconds) * 1000 + Math.floor(at.nanos / 1e6) : Date.now(),
        };
        break;
      }
    }
  }
  return next;
}

/** reduceRun moves a compare on by one step: it is done only once the server said so, since only then is it held. */
export const reduceRun = reducer<Run, CompareDataResponse>({
  idle: idleRun,
  told: toldRun,
  clean: (run) => run.readTime !== undefined,
});

/** begun is a compare of specs as it starts. */
export function begun(specs: readonly Spec[], time: number): Run {
  return { ...reduceRun(idleRun, { type: "start", time }), specs };
}

/** differing is how many of a table's rows the two sides do not share. */
export function differing(result: DataTableResult): bigint {
  return result.inserts + result.updates + result.deletes;
}

/** aside is how many of a file's keys and rows are compared with nothing. */
function aside(result: DataTableResult): bigint {
  return result.repeatedKeys + result.notCompared;
}

/** progressOf is how much of a compare is done, in percent, or nothing where nothing says. */
export function progressOf(run: Run): number | undefined {
  if (run.tables.length === 0) {
    return undefined;
  }
  const { reading } = run;
  const table = reading && !run.results[reading.table] ? run.tables[reading.table] : undefined;
  const share = (rows: bigint, of: number) => (of > 0 ? Math.min(1, Number(rows) / of) : 0);
  const part =
    !reading || !table
      ? 0
      : reading.done > 0
        ? reading.done
        : (share(reading.sourceRows, table.sourceRows) +
            share(reading.targetRows, table.targetRows)) /
          2;
  return (100 * (compared(run) + part)) / run.tables.length;
}

/** Standing is where one table of a compare stands. */
export type Standing = "unread" | "reading" | "differs" | "same" | "failed";

export function standing(run: Run, table: number): Standing {
  const result = run.results[table];
  if (!result) {
    return running(run) && run.reading?.table === table ? "reading" : "unread";
  }
  if (result.error !== "") {
    return "failed";
  }
  return differing(result) + aside(result) > 0n ? "differs" : "same";
}

/** Sections are a compare's tables by where they stand, each by its place in the compare. */
export interface Sections {
  differ: number[];
  failed: number[];
  same: number[];
  unread: number[];
}

/**
 * sections files the tables a filter's words find under where they stand: what differs and what failed are what
 * a compare is read for, and the rest is counted.
 */
export function sections(run: Run, needle: string): Sections {
  const found = finds(needle);
  const out: Sections = { differ: [], failed: [], same: [], unread: [] };
  run.tables.forEach((table, i) => {
    if (!found(`${table.source} ${table.target}`)) {
      return;
    }
    const at = standing(run, i);
    out[at === "differs" ? "differ" : at === "reading" ? "unread" : at].push(i);
  });
  return out;
}

/** compared is how many of a compare's tables have a result. */
export function compared(run: Run): number {
  return run.results.filter((r) => r !== undefined).length;
}

/** sameRows is how many rows the tables listed hold the same on both sides. */
export function sameRows(run: Run, tables: readonly number[]): bigint {
  return tables.reduce((sum, i) => sum + (run.results[i]?.same ?? 0n), 0n);
}

/** SyncRun is one sync of a compare's checked rows, as its events have told it so far. */
export interface SyncRun extends Lifecycle {
  /** writing is the table being written and how many of its rows are. */
  writing?: { table: number; rows: bigint };
  done?: DataSyncDone;
}

export const idleSync: SyncRun = { phase: "idle", startTime: 0, endTime: 0 };

/** reduceSync moves a sync on by one step: it is done once the server said what it wrote, which it says after the commit. */
export const reduceSync = reducer<SyncRun, SyncDataResponse>({
  idle: idleSync,
  told: (run, events) => {
    let next = run;
    for (const { event } of events) {
      if (event.case === "progress") {
        next = { ...next, writing: event.value };
      } else if (event.case === "done") {
        next = { ...next, writing: undefined, done: event.value };
      }
    }
    return next;
  },
  clean: (run) => run.done !== undefined,
});

/** Wrote is what a writing tells: of a compare's checked rows as SQL, of a pair's report, or of an export to edit. */
export type Wrote = WriteDataSyncResponse | WriteDataReportResponse | ExportForEditingResponse;

/** ScriptRun is one writing of the checked rows as SQL, to a file or as text, or of a report. */
export interface ScriptRun extends Lifecycle {
  rows: bigint;
  script?: DataScript | DataReport | EditableExport;
}

export const idleScript: ScriptRun = { phase: "idle", startTime: 0, endTime: 0, rows: 0n };

export const reduceScript = reducer<ScriptRun, Wrote>({
  idle: idleScript,
  told: (run, events) => {
    let next = run;
    for (const { event } of events) {
      if (event.case === "progress") {
        next = { ...next, rows: event.value.rows };
      } else if (event.case === "done") {
        next = { ...next, rows: event.value.rows, script: event.value };
      }
    }
    return next;
  },
  clean: (run) => run.script !== undefined,
});

/** cascadesOf are the rows of other tables a refused sync would lose or change, which it waits to be agreed to. */
export function cascadesOf(error: unknown): DataCascade[] | undefined {
  if (!(error instanceof ConnectError)) {
    return undefined;
  }
  return error.findDetails(DataCascadesSchema)[0]?.cascades;
}

/** refusalOf is which table's rows a sync was refused for. */
export function refusalOf(error: unknown): DataSyncRefusal | undefined {
  if (!(error instanceof ConnectError)) {
    return undefined;
  }
  return error.findDetails(DataSyncRefusalSchema)[0];
}

/** notHeld reports a compare the server's session has let go of: it keeps the last few, of open connections. */
export function notHeld(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.NotFound;
}

/** tooLong reports a script refused as text since it is longer than an editor is handed: a file takes it. */
export function tooLong(error: unknown): boolean {
  return (
    error instanceof ConnectError &&
    error.code === Code.FailedPrecondition &&
    refusalOf(error) === undefined
  );
}

/**
 * unsure reports a sync that ended without the server's word on it: the page lost it, so whether its one
 * transaction was committed is not known here. Any other failure is the server's refusal, and wrote nothing.
 */
export function unsure(error: unknown): boolean {
  return (
    !(error instanceof ConnectError) ||
    [Code.Unavailable, Code.Unknown, Code.Canceled, Code.DeadlineExceeded].includes(error.code)
  );
}

/** cascadeWords says what a foreign key does to the rows a delete reaches, after their count and table. */
export function cascadeWords(cascade: DataCascade): string {
  const one = cascade.rows === 1n && !cascade.more;
  switch (cascade.onDelete) {
    case "set null":
      return one ? "has its reference set to NULL" : "have their reference set to NULL";
    case "set default":
      return one
        ? "has its reference set to its default"
        : "have their reference set to its default";
    default:
      return one ? "is deleted too" : "are deleted too";
  }
}
