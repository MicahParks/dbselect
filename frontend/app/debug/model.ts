import { timestampMs } from "@bufbuild/protobuf/wkt";

import {
  type DebugBreakpoint,
  DebugBreakpointState,
  DebugComparison,
  DebugEndReason,
  type DebugEnded,
  type DebugFrame,
  type DebugPasses,
  DebugPauseReason,
  type DebugUnit,
  DebugUnitKind,
  type DebugVariable,
  type StartDebugResponse,
} from "~/gen/dbselect/v1/debug_pb";
import type { QueryError } from "~/gen/dbselect/v1/result_pb";
import { RoutinePart } from "~/gen/dbselect/v1/routine_pb";
import { countOf, formatCount, listOf } from "~/lib/text";

/** UnitRef is code of the database's that a breakpoint stands in, as the app keeps it. */
export interface UnitRef {
  kind: DebugUnitKind;
  schema: string;
  id: string;
  part: RoutinePart;
  /** name is the unit as it is shown. */
  name: string;
}

/** unitKey names a unit in what the app keeps, whatever it is shown as. */
export function unitKey(unit: Pick<UnitRef, "kind" | "schema" | "id" | "part">): string {
  const part = unit.part === RoutinePart.BODY ? RoutinePart.BODY : RoutinePart.SOURCE;
  return `${unit.kind}\n${unit.schema}\n${unit.id}\n${part}`;
}

/** refOf is a unit the server named, kept. */
export function refOf(unit: DebugUnit): UnitRef {
  return { kind: unit.kind, schema: unit.schema, id: unit.id, part: unit.part, name: unit.name };
}

/** routineUnit is the unit a routine's tab shows: a package's body, or a routine's source. */
export function routineUnit(schema: string, id: string, body: boolean, name: string): UnitRef {
  return {
    kind: DebugUnitKind.ROUTINE,
    schema,
    id,
    part: body ? RoutinePart.BODY : RoutinePart.SOURCE,
    name,
  };
}

/** Said is what the debugger last answered of a breakpoint that is not simply set. */
interface Said {
  state: "moved" | "refused" | "pending";
  /** from is the line a moved one was asked for on. */
  from?: number;
  why: string;
}

/** Condition is what must hold for a breakpoint to stop the run: one variable compared with one value. */
export interface Condition {
  /** path is a variable's name, or its path. */
  path: string;
  comparison: DebugComparison;
  /** value is one value, without quotes. A test for NULL has none. */
  value: string;
}

/** comparisons are the comparisons a condition makes, each as it is written. */
export const comparisons: readonly { comparison: DebugComparison; sign: string }[] = [
  { comparison: DebugComparison.EQUAL, sign: "=" },
  { comparison: DebugComparison.NOT_EQUAL, sign: "<>" },
  { comparison: DebugComparison.LESS, sign: "<" },
  { comparison: DebugComparison.LESS_OR_EQUAL, sign: "<=" },
  { comparison: DebugComparison.GREATER, sign: ">" },
  { comparison: DebugComparison.GREATER_OR_EQUAL, sign: ">=" },
  { comparison: DebugComparison.IS_NULL, sign: "is null" },
  { comparison: DebugComparison.IS_NOT_NULL, sign: "is not null" },
];

/** takesNoValue is true of the tests for NULL. */
export function takesNoValue(comparison: DebugComparison): boolean {
  return comparison === DebugComparison.IS_NULL || comparison === DebugComparison.IS_NOT_NULL;
}

/** conditionSays writes a condition as it is read: the variable, the comparison, and the value. */
export function conditionSays(condition: Condition): string {
  const sign = comparisons.find((c) => c.comparison === condition.comparison)?.sign ?? "=";
  if (takesNoValue(condition.comparison)) {
    return `${condition.path} ${sign}`;
  }
  return `${condition.path} ${sign} ${condition.value === "" ? "''" : condition.value}`;
}

/** Point is a breakpoint: a line of a unit's source, kept for the database whether or not a run is going. */
export interface Point {
  id: string;
  unit: UnitRef;
  line: number;
  disabled: boolean;
  /** condition is what must hold for it to stop the run. Without one it stops each time. */
  condition?: Condition;
  /** pass is the first pass it stops at, from 2 on. Without one it stops at the first. */
  pass?: number;
  said?: Said;
}

/** PASS_MAX is the greatest pass a breakpoint takes, which is what a request carries. */
export const PASS_MAX = 4_294_967_295;

/** passOf reads a pass as it is typed: undefined for none and for the first, NaN for what is no pass. */
export function passOf(text: string): number | undefined {
  const typed = text.trim();
  if (typed === "") {
    return undefined;
  }
  const pass = /^\d+$/.test(typed) ? Number(typed) : Number.NaN;
  if (Number.isNaN(pass) || pass < 1 || pass > PASS_MAX) {
    return Number.NaN;
  }
  return pass === 1 ? undefined : pass;
}

/** whenSays is what a breakpoint waits for before it stops the run, or empty for one that stops each time. */
export function whenSays(p: Pick<Point, "condition" | "pass">): string {
  return [
    p.condition ? `only when ${conditionSays(p.condition)}` : "",
    p.pass === undefined ? "" : `from pass ${formatCount(p.pass)}`,
  ]
    .filter(Boolean)
    .join(", ");
}

/**
 * passSays is a breakpoint's count while a run is on: the passes it has had, and of how many before it stops. It is
 * empty for one the run has not come to and that waits for no pass.
 */
export function passSays(passes: number, pass: number | undefined): string {
  if (pass !== undefined && passes < pass) {
    return `pass ${formatCount(passes)} of ${formatCount(pass)}`;
  }
  return passes === 0 ? "" : `pass ${formatCount(passes)}`;
}

/** landing is the line a breakpoint asked for on line stands on: the next that takes one, or none. */
function landing(breakable: readonly number[] | undefined, line: number): number | undefined {
  if (!breakable || breakable.length === 0) {
    return line;
  }
  return breakable.find((l) => l >= line);
}

/** Toggled is a set of breakpoints after a click in the gutter, and what to say of the click. */
export interface Toggled {
  points: Point[];
  said: string;
}

/**
 * toggled removes the unit's breakpoint on line, or sets one there: on the next line that takes one where line
 * takes none, and nowhere where none after it does.
 */
export function toggled(
  points: Point[],
  unit: UnitRef,
  line: number,
  breakable: readonly number[] | undefined,
  id: string,
): Toggled {
  const key = unitKey(unit);
  const here = (p: Point, at: number) => unitKey(p.unit) === key && p.line === at;
  if (points.some((p) => here(p, line))) {
    return {
      points: points.filter((p) => !here(p, line)),
      said: `Breakpoint removed from line ${line}`,
    };
  }
  const lands = landing(breakable, line);
  if (lands === undefined) {
    return { points, said: `No line from ${line} on takes a breakpoint` };
  }
  if (points.some((p) => here(p, lands))) {
    return { points, said: `Line ${line} takes no breakpoint, and line ${lands} has one` };
  }
  return {
    points: sorted([
      ...points,
      lands === line
        ? { id, unit, line, disabled: false }
        : { id, unit, line: lands, disabled: false, said: { state: "moved", from: line, why: "" } },
    ]),
    said:
      lands === line
        ? `Breakpoint set on line ${line}`
        : `Breakpoint set on line ${lands}, the next that takes one`,
  };
}

function sorted(points: Point[]): Point[] {
  return [...points].sort(
    (a, b) => a.unit.name.localeCompare(b.unit.name) || a.line - b.line || a.id.localeCompare(b.id),
  );
}

/** relined gives a unit's breakpoints the lines an edit of its source moved them to. Two on one line become one. */
export function relined(points: Point[], key: string, lines: ReadonlyMap<string, number>): Point[] {
  const taken = new Set<number>();
  const next: Point[] = [];
  for (const p of points) {
    if (unitKey(p.unit) !== key) {
      next.push(p);
      continue;
    }
    const line = lines.get(p.id) ?? p.line;
    if (taken.has(line)) {
      continue;
    }
    taken.add(line);
    next.push(line === p.line ? p : { ...p, line, said: undefined });
  }
  return sorted(next);
}

/** answered are the breakpoints as the debugger says they now stand: moved, refused, waiting, or set. */
export function answered(points: Point[], answers: readonly DebugBreakpoint[]): Point[] {
  const by = new Map(answers.map((a) => [a.id, a]));
  return sorted(
    points.map((p) => {
      const a = by.get(p.id);
      if (!a) {
        return p;
      }
      switch (a.state) {
        case DebugBreakpointState.MOVED:
          return a.line === p.line
            ? p
            : { ...p, line: a.line, said: { state: "moved", from: p.line, why: a.why } };
        case DebugBreakpointState.REFUSED:
          return { ...p, said: { state: "refused", why: a.why } };
        case DebugBreakpointState.PENDING:
          return { ...p, said: { state: "pending", why: a.why } };
        case DebugBreakpointState.SET:
          return p.said?.state === "moved" ? p : { ...p, said: undefined };
      }
      return p;
    }),
  );
}

/** requested are the breakpoints as a request names them. */
export function requested(points: Point[]) {
  return points.map((p) => ({
    id: p.id,
    unit: { kind: p.unit.kind, schema: p.unit.schema, id: p.unit.id, part: p.unit.part },
    line: p.line,
    disabled: p.disabled,
    condition: p.condition && {
      path: p.condition.path,
      comparison: p.condition.comparison,
      value: takesNoValue(p.condition.comparison) ? "" : p.condition.value,
    },
    pass: p.pass ?? 0,
  }));
}

/** sentence ends what the server said as a sentence ends, where it does not. */
export function sentence(text: string): string {
  const trimmed = text.trim();
  return trimmed === "" || /[.!?…]$/.test(trimmed) ? trimmed : `${trimmed}.`;
}

/** pointSays is what the breakpoints' list and the gutter say of one. */
export function pointSays(p: Point): string {
  switch (p.said?.state) {
    case "moved":
      return sentence(
        `Moved from line ${p.said.from}${p.said.why === "" ? ": that line takes none" : `: ${p.said.why}`}`,
      );
    case "refused":
      return sentence(`Not set${p.said.why === "" ? "" : `: ${p.said.why}`}`);
    case "pending":
      return "Set at the routine's next stop.";
  }
  return p.disabled ? "Off: the routine does not stop here." : "";
}

/** Phase is where a run stands. */
type Phase = "starting" | "running" | "paused" | "returned" | "ended";

/** Session is one run of the debugger as its stream has told it so far. */
export interface Session {
  phase: Phase;
  /** waiting names the session that holds the lock the routine waits for, while it runs and waits for one. */
  waiting: string;
  /** frames are the call stack of the last stop, or of a failure's end, the innermost first. */
  frames: DebugFrame[];
  reason: DebugPauseReason;
  /** hit are the breakpoints of the line it stopped at. */
  hit: string[];
  /** unjudged are the breakpoints it stopped at because their condition could not be judged, each with why. */
  unjudged: { id: string; why: string }[];
  /** passed is how often it came by a breakpoint that did not stop it, since it was last resumed. */
  passed: number;
  /** passes are each breakpoint's since the run began, by its id: those the run has not come to have none. */
  passes: Readonly<Record<string, number>>;
  exception?: QueryError;
  /** refused says why the step last asked for was not taken. */
  refused: string;
  /** endTime is when a paused or returned run ends itself, on this machine's clock, in milliseconds. */
  endTime?: number;
  /** stops counts the pauses, so what is read at one is not taken for another's. */
  stops: number;
  /** wrote is false where a returned routine left nothing open: it changed nothing, or committed what it changed. */
  wrote: boolean;
  notUndone: string[];
  ended?: DebugEnded;
}

export const fresh: Session = {
  phase: "starting",
  waiting: "",
  frames: [],
  reason: DebugPauseReason.UNSPECIFIED,
  hit: [],
  unjudged: [],
  passed: 0,
  passes: {},
  refused: "",
  stops: 0,
  wrote: false,
  notUndone: [],
};

/** told is a session after one more event of its stream. What a run prints and returns is not the session's. */
export function told(session: Session, event: StartDebugResponse["event"]): Session {
  switch (event.case) {
    case "started":
      return session.phase === "starting" ? { ...session, phase: "running" } : session;
    case "running":
      return {
        ...session,
        phase: "running",
        waiting: event.value.waiting,
        passed: event.value.passed,
        passes: passesOf(event.value.passes),
        unjudged: [],
        refused: "",
        endTime: undefined,
      };
    case "paused":
      return {
        ...session,
        phase: "paused",
        waiting: "",
        frames: event.value.frames,
        reason: event.value.reason,
        hit: event.value.breakpointIds,
        unjudged: event.value.unjudged.map((u) => ({ id: u.breakpointId, why: u.why })),
        passed: 0,
        exception: event.value.exception,
        refused: event.value.refused,
        endTime: event.value.endTime ? timestampMs(event.value.endTime) : undefined,
        stops: session.stops + 1,
      };
    case "returned":
      return {
        ...session,
        phase: "returned",
        waiting: "",
        passed: 0,
        unjudged: [],
        refused: "",
        wrote: event.value.wrote,
        notUndone: event.value.notUndone,
        endTime: event.value.endTime ? timestampMs(event.value.endTime) : undefined,
      };
    case "ended":
      return {
        ...session,
        phase: "ended",
        waiting: "",
        endTime: undefined,
        ended: event.value,
        frames: event.value.frames.length > 0 ? event.value.frames : session.frames,
        notUndone: event.value.notUndone.length > 0 ? event.value.notUndone : session.notUndone,
      };
  }
  return session;
}

/** passesOf are the passes a run tells, by breakpoint. */
export function passesOf(passes: readonly DebugPasses[]): Record<string, number> {
  return Object.fromEntries(passes.map((p) => [p.breakpointId, p.passes]));
}

/** frameKey names a frame from one stop to the next: how deep it is from the outermost, and the code it is in. */
export function frameKey(frames: readonly DebugFrame[], index: number): string {
  const frame = frames.find((f) => f.index === index);
  const depth = frames.length - 1 - frames.findIndex((f) => f.index === index);
  return `${depth}\n${frame?.unit ? unitKey(frame.unit) : (frame?.name ?? "")}`;
}

/** valueText is a variable's value as it is compared and copied: undefined where there is none to show. */
export function valueText(v: DebugVariable): string | null | undefined {
  if (v.unshown !== "" || !v.value) {
    return undefined;
  }
  return v.value.isNull ? null : v.value.text;
}

/** valueShown is a value in words for a sentence. */
export function valueShown(text: string | null | undefined): string {
  return text === undefined ? "not shown" : text === null ? "NULL" : text === "" ? "empty" : text;
}

/**
 * Values remembers what each variable held at the stop before, by frame and path, so the one that just changed is
 * marked with what it was.
 */
export class Values {
  private before = new Map<string, string | null | undefined>();
  private now = new Map<string, string | null | undefined>();

  /** stopped is a new stop: what was read at the last is now what was. */
  stopped(): void {
    for (const [key, value] of this.now) {
      this.before.set(key, value);
    }
    this.now = new Map();
  }

  /** read takes the variables of a frame as they are now. */
  read(frame: string, variables: readonly DebugVariable[]): void {
    for (const v of variables) {
      this.now.set(`${frame}\n${v.path}`, valueText(v));
    }
  }

  /** was is what a variable held before where that is not what it holds now: { text } since null is a value. */
  was(frame: string, v: DebugVariable): { text: string | null | undefined } | undefined {
    const key = `${frame}\n${v.path}`;
    if (!this.before.has(key)) {
      return undefined;
    }
    const before = this.before.get(key);
    return before === valueText(v) ? undefined : { text: before };
  }

  /** set is a value the customer gave: what it replaced is what was, whatever the variable held a stop ago. */
  set(frame: string, before: DebugVariable, after: DebugVariable): void {
    const key = `${frame}\n${before.path}`;
    this.before.set(key, valueText(before));
    this.now.set(key, valueText(after));
  }
}

/** timeLeft writes how long is left until end, as a clock counts down: 14:32, 0:45, 1:02:03. */
export function timeLeft(end: number, now: number): string {
  const seconds = Math.max(0, Math.ceil((end - now) / 1000));
  const h = Math.floor(seconds / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  const s = String(seconds % 60).padStart(2, "0");
  return h > 0 ? `${h}:${String(m).padStart(2, "0")}:${s}` : `${m}:${s}`;
}

/** minutesText writes a limit in words: "2 minutes", "1 hour", "30 seconds". */
export function minutesText(ms: number): string {
  const seconds = Math.round(ms / 1000);
  if (seconds >= 3600 && seconds % 3600 === 0) {
    return countOf(seconds / 3600, "hour");
  }
  if (seconds < 120 && seconds % 60 !== 0) {
    return countOf(seconds, "second");
  }
  return countOf(Math.round(seconds / 60), "minute");
}

/** limitChoices are the pause limits offered, in milliseconds: the server's own, and round ones up to its longest. */
export function limitChoices(limit: number, longest: number): number[] {
  const round = [2, 5, 15, 30, 60].map((m) => m * 60_000).filter((ms) => ms <= longest);
  return [...new Set([...round, limit])].filter((ms) => ms > 0).sort((a, b) => a - b);
}

const reasons: Partial<Record<DebugPauseReason, string>> = {
  [DebugPauseReason.START]: "at its first line",
  [DebugPauseReason.BREAKPOINT]: "at a breakpoint",
  [DebugPauseReason.STEP]: "after a step",
  [DebugPauseReason.EXCEPTION]: "on an exception",
};

/** frameName is what a frame is called: its routine, else its unit, else the statement it is. */
export function frameName(frame: DebugFrame | undefined): string {
  return frame?.name || frame?.unit?.name || "the statement";
}

/** lineOf is a frame's line in words, or empty where the server does not say it. */
export function lineOf(frame: DebugFrame | undefined): string {
  return frame && frame.line > 0 ? `line ${frame.line}` : "";
}

/** stopSays is a stop as it is announced: where, and why. */
export function stopSays(session: Session): string {
  const top = session.frames[0];
  const line = lineOf(top);
  const where = top ? `${line === "" ? "in" : `on ${line} of`} ${frameName(top)}` : "";
  const paused = ["Paused", where, reasons[session.reason] ?? ""].filter(Boolean).join(" ");
  return session.unjudged.length > 0 ? `${paused}. ${unjudgedSays(session.unjudged)}` : paused;
}

/** unjudgedSays says that a stop is one no condition asked for: it could not be judged, and why. */
export function unjudgedSays(unjudged: Session["unjudged"]): string {
  const [first] = unjudged;
  return first
    ? `It stopped because the breakpoint's condition could not be judged. ${sentence(first.why)}`
    : "";
}

/** passedSays counts the times a running routine came by a breakpoint that did not stop it. */
export function passedSays(passed: number): string {
  if (passed === 0) {
    return "";
  }
  return `Came by a breakpoint ${passed === 1 ? "once" : `${formatCount(passed)} times`}, which did not stop it.`;
}

/** reasonSays is why a run stopped where it did, in a few words. */
export function reasonSays(reason: DebugPauseReason): string {
  return reasons[reason] ?? "";
}

/** Outcome is how a run ended, said once: a word for a chip, a sentence, and whether it needs an eye. */
export interface Outcome {
  word: string;
  says: string;
  tone: "success" | "neutral" | "warning" | "danger";
}

/**
 * outcomeOf says what became of a run that ended, and of what it wrote. limit is how long it could stand paused, and
 * committed is true of a run that had no transaction of its own: nothing of it is rolled back.
 */
export function outcomeOf(
  ended: DebugEnded,
  wrote: boolean,
  limit: number,
  committed = false,
): Outcome {
  const stays = "What it committed as it ran stays.";
  const undone = committed ? stays : "What it wrote is rolled back.";
  switch (ended.reason) {
    case DebugEndReason.RETURNED:
      if (ended.kept) {
        return {
          word: "kept",
          says: "It returned, and what it wrote is committed.",
          tone: "success",
        };
      }
      if (committed) {
        return { word: "returned", says: `It returned. ${stays}`, tone: "neutral" };
      }
      return wrote
        ? { word: "rolled back", says: `It returned. ${undone}`, tone: "neutral" }
        : {
            word: "returned",
            says: "It returned with no change left open, so there was nothing to keep or roll back.",
            tone: "neutral",
          };
    case DebugEndReason.FAILED:
      return { word: "failed", says: `An exception ended it. ${undone}`, tone: "danger" };
    case DebugEndReason.STOPPED:
      return { word: "stopped", says: `You stopped it before its end. ${undone}`, tone: "neutral" };
    case DebugEndReason.TIMED_OUT:
      return {
        word: "timed out",
        says: `It stood longer than ${minutesText(limit)}, so it was stopped. ${undone}`,
        tone: "warning",
      };
    case DebugEndReason.LOST:
      if (ended.keptUnknown) {
        return {
          word: "not known",
          says: "Its connection ended as it was committed: what it wrote may be kept, or rolled back.",
          tone: "danger",
        };
      }
      return {
        word: "lost",
        says: committed
          ? `Its connection ended. ${stays}`
          : "Its connection ended. The database rolls back what it wrote.",
        tone: "danger",
      };
  }
  return { word: "ended", says: `It ended. ${undone}`, tone: "neutral" };
}

/** leavesSays names what no rollback takes back, as one sentence, or empty where nothing is named. */
export function leavesSays(notUndone: readonly string[]): string {
  return notUndone.length === 0
    ? ""
    : sentence(`A rollback does not take back ${listOf([...notUndone])}`);
}

/** waitersSay counts the sessions that wait for what the run holds. */
export function waitersSay(waiting: number): string {
  return waiting === 1 ? "1 session waits" : `${waiting} sessions wait`;
}
