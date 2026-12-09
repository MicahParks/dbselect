import type { DumpFormat, DumpSwitch } from "~/gen/dbselect/v1/connection_pb";
import type { ToolRunEvent } from "~/gen/dbselect/v1/database_tools_pb";

/**
 * CLEAN is the restore switch that drops what the file holds before making it again, by the id every engine's
 * traits give it: with it on, a restore takes the database's name typed.
 */
export const CLEAN = "clean";

/** Scope is how much of a database a dump takes. */
export type Scope = "database" | "schemas" | "tables";

/** Table is a table picked for a dump. */
export interface Table {
  schema: string;
  name: string;
}

/**
 * fileName is the name a dump is offered: the database, the day, and the format's extension. A database that is
 * a file is named by the file, without its own extension, and what a file name cannot hold becomes a dash.
 */
export function fileName(database: string, extension: string, day = new Date()): string {
  const base = (database.split(/[\\/]/).pop() ?? "").replace(/\.[A-Za-z0-9]+$/, "");
  const safe = base.replace(/[^\w.-]+/g, "-").replace(/^[-.]+|[-.]+$/g, "");
  const two = (n: number) => String(n).padStart(2, "0");
  const date = `${day.getFullYear()}-${two(day.getMonth() + 1)}-${two(day.getDate())}`;
  return `${safe || "database"}-${date}${extension}`;
}

/** nameOf is a database as a dialog names it: its file's name, where the database is a path on its server. */
export function nameOf(database: string): string {
  return database.split(/[\\/]/).pop() || database;
}

/** formatOf is the format a file's name says it is, by its extension, the longest that fits. */
export function formatOf(path: string, formats: readonly DumpFormat[]): DumpFormat | undefined {
  const name = path.toLowerCase();
  return formats
    .filter((f) => f.extension !== "" && name.endsWith(f.extension.toLowerCase()))
    .sort((a, b) => b.extension.length - a.extension.length)[0];
}

/** reformatted is a path whose extension follows its format: one that ended in the old format's ends in the new's. */
export function reformatted(path: string, from: DumpFormat | undefined, to: DumpFormat): string {
  if (
    !from ||
    from.extension === "" ||
    !path.toLowerCase().endsWith(from.extension.toLowerCase())
  ) {
    return path;
  }
  return path.slice(0, path.length - from.extension.length) + to.extension;
}

/** offered are the switches of a dump, or of a restore. */
export function offered(switches: readonly DumpSwitch[], restore: boolean): DumpSwitch[] {
  return switches.filter((s) => s.restore === restore);
}

/** startsOn are the switches of a dump, or of a restore, that are on until one is turned. */
export function startsOn(switches: readonly DumpSwitch[], restore: boolean): string[] {
  return offered(switches, restore)
    .filter((s) => s.on)
    .map((s) => s.id);
}

/** toolOf is the tool a command line runs: its first word, without the directory it was found in. */
export function toolOf(command: string): string {
  const first = command.trim().match(/^"([^"]+)"|^'([^']+)'|^(\S+)/);
  const path = first?.[1] ?? first?.[2] ?? first?.[3] ?? "";
  return (path.split(/[\\/]/).pop() ?? "").replace(/\.exe$/i, "");
}

/**
 * lastWords are what a tool said as it failed, for a run its exit code alone ended: its last line that names an
 * error before a colon ("pg_dump: error: …", "Parse error near line 3: …"), which a line that only points at one
 * (sqlite3's "^--- error here") is not, else its last line that names one at all, else its last line.
 */
export function lastWords(lines: readonly string[]): string | undefined {
  const said = lines.filter((line) => line.trim() !== "");
  return (
    said.findLast((line) => /\b(error|fatal)\b[^:]*:/i.test(line)) ??
    said.findLast((line) => /\b(error|fatal)\b/i.test(line)) ??
    said.at(-1)
  );
}

/** KEPT is how many of a tool's lines are kept to show: a restore of a large database writes a line an object. */
export const KEPT = 2000;

/** Phase is where a run of a tool stands. */
type Phase = "idle" | "running" | "cancelling" | "done" | "failed" | "cancelled";

/** Run is one run of a database's tool, as its events have told it so far. */
export interface Run {
  phase: Phase;
  /** command is the command line as run, which holds no secret. */
  command: string;
  /** lines are the tool's messages, the latest KEPT of them; cut counts those before them. */
  lines: string[];
  cut: number;
  /** bytes is how much of the file is written or read. */
  bytes: bigint;
  /** ended is set once the tool has exited: how, and for a dump the server keeps, where. */
  ended?: { exitCode: number; serverFile: string };
  /** error is what stopped the run where the tool did not get to say. */
  error?: unknown;
  /** startTime and endTime are when it began and when it stopped, in milliseconds. */
  startTime: number;
  endTime: number;
}

export const idle: Run = {
  phase: "idle",
  command: "",
  lines: [],
  cut: 0,
  bytes: 0n,
  startTime: 0,
  endTime: 0,
};

/** Step is what moves a run on. */
export type Step =
  | { type: "start"; time: number }
  | { type: "events"; events: readonly ToolRunEvent[] }
  | { type: "cancelling" }
  /** closed is the stream ending: by itself, by an error, or because the customer cancelled. */
  | { type: "closed"; time: number; cancelled: boolean; error?: unknown }
  | { type: "reset" };

function told(run: Run, events: readonly ToolRunEvent[]): Run {
  const next = { ...run, lines: run.lines };
  let lines: string[] | undefined;
  for (const { event } of events) {
    switch (event.case) {
      case "command":
        next.command = event.value;
        break;
      case "output":
        lines ??= [...run.lines];
        lines.push(event.value);
        break;
      case "bytes":
        next.bytes = event.value;
        break;
      case "end":
        next.ended = { exitCode: event.value.exitCode, serverFile: event.value.serverFile };
        // A tool that writes on the server reports no size: the bytes counted so far stand.
        next.bytes = event.value.bytes > 0n ? event.value.bytes : next.bytes;
        break;
    }
  }
  if (lines) {
    const over = Math.max(0, lines.length - KEPT);
    next.lines = over > 0 ? lines.slice(over) : lines;
    next.cut = run.cut + over;
  }
  return next;
}

/** reduce moves a run on by one step. */
export function reduce(run: Run, step: Step): Run {
  switch (step.type) {
    case "start":
      return { ...idle, phase: "running", startTime: step.time, endTime: step.time };
    case "events":
      return told(run, step.events);
    case "cancelling":
      return run.phase === "running" ? { ...run, phase: "cancelling" } : run;
    case "closed": {
      const clean = step.error === undefined && run.ended?.exitCode === 0;
      const phase = clean ? "done" : step.cancelled ? "cancelled" : "failed";
      return { ...run, phase, error: clean ? undefined : step.error, endTime: step.time };
    }
    case "reset":
      return idle;
  }
}

/** running reports a run that has not stopped. */
export function running(run: Run): boolean {
  return run.phase === "running" || run.phase === "cancelling";
}
