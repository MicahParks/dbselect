import { Code, ConnectError } from "@connectrpc/connect";
import { useSyncExternalStore } from "react";

import type { RunTarget } from "~/editor/sql-editor";
import { TargetFailure } from "~/gen/dbselect/v1/dbselect_service_pb";
import { ResultRows } from "~/grid/result-rows";
import { client, errorMessage, parametersNeeded, writesToConfirm } from "~/lib/api";
import {
  lacking,
  ManyRows,
  mergeColumns,
  sameColumns,
  type Answer,
  type AnswerState,
  type ManyColumn,
  type Named,
} from "./many";
import { requested, type Parameters } from "./parameters";
import { ofConnection, ofTab, tabPlace, type TabPlace } from "./tab-place";

/** ManyRun is one statement run on many databases, and what each answered. */
export interface ManyRun {
  place: TabPlace;
  queryId: string;
  sql: string;
  /** offset is where sql starts within the editor's text, in UTF-16 units. */
  offset: number;
  cursor?: number;
  /** statement is the part of sql that ran, in code points, once the server has said so. */
  statement?: { offset: number; length: number };
  parameters: Parameters;
  asWritten: boolean;
  status: "running" | "done" | "cancelled";
  answers: Answer[];
  columns: ManyColumn[];
  /** rows are every answer's, one store until the columns change or an answer is taken back. */
  rows: ManyRows;
  /** kept is how many rows the store held when this state of the run was made. */
  kept: number;
  durationMs: bigint;
  startedAt: number;
  /** error is a run that could not be sent, or whose stream was lost. */
  error?: string;
}

/** Refused is why no database was sent a run: the tab shows the one before it still. */
type Refused =
  | { kind: "unfit"; why: string }
  | { kind: "writes" }
  | { kind: "needs"; missing: string[]; unreadable: string[]; at: number };

const states: Record<TargetFailure, AnswerState> = {
  [TargetFailure.UNSPECIFIED]: "failed",
  [TargetFailure.NOT_RUN]: "not-run",
  [TargetFailure.UNREACHED]: "failed",
  [TargetFailure.REFUSED]: "failed",
  [TargetFailure.CANCELLED]: "cancelled",
};

function waiting(named: Named): Answer {
  const { ref, name, color } = named;
  return { ref, name, color, state: "waiting", columns: [], cut: false, durationMs: 0n };
}

function refusalOf(err: unknown, at: number): Refused | undefined {
  const needs = parametersNeeded(err);
  if (needs) {
    return { kind: "needs", missing: needs.missing, unreadable: needs.unreadable, at };
  }
  if (writesToConfirm(err)) {
    return { kind: "writes" };
  }
  return err instanceof ConnectError && err.code === Code.InvalidArgument
    ? { kind: "unfit", why: errorMessage(err) }
    : undefined;
}

/** ManyRunStore keeps the latest run on many databases of each query tab, for the life of the tab. */
class ManyRunStore {
  private readonly runs = new Map<TabPlace, ManyRun>();
  private readonly streams = new Map<TabPlace, AbortController>();
  private readonly listeners = new Map<TabPlace, Set<() => void>>();
  private readonly pending = new Set<TabPlace>();

  get(place: TabPlace): ManyRun | undefined {
    return this.runs.get(place);
  }

  subscribe(place: TabPlace, listener: () => void): () => void {
    const set = this.listeners.get(place) ?? new Set();
    this.listeners.set(place, set);
    set.add(listener);
    return () => {
      set.delete(listener);
    };
  }

  /** forget drops a tab's run on a connection, and stops it where it still goes: one that ran on its own database. */
  forget(place: TabPlace): void {
    this.streams.get(place)?.abort();
    this.streams.delete(place);
    if (this.runs.delete(place)) {
      this.notify(place);
    }
  }

  /** forgetTab drops a closed tab's runs, and forgetConnection a closed connection's. */
  forgetTab(tabId: string): void {
    ofTab([...this.runs.keys()], tabId).forEach((place) => this.forget(place));
  }

  forgetConnection(connectionId: string): void {
    ofConnection([...this.runs.keys()], connectionId).forEach((place) => this.forget(place));
  }

  start(
    tabId: string,
    connectionId: string,
    { text: sql, offset, cursor }: RunTarget,
    on: Named[],
    { parameters, asWritten }: { parameters: Parameters; asWritten: boolean },
  ): Promise<ManyRun | Refused> {
    const answers = on.map(waiting);
    const run: ManyRun = {
      place: tabPlace(connectionId, tabId),
      queryId: crypto.randomUUID(),
      sql,
      offset,
      cursor,
      parameters,
      asWritten,
      status: "running",
      answers,
      columns: [],
      rows: new ManyRows([], { columns: [], places: [] }),
      kept: 0,
      durationMs: 0n,
      startedAt: Date.now(),
    };
    return this.stream(connectionId, run, [...answers.keys()]);
  }

  /** again runs what ran, not the editor's text by now, on the databases that gave no answer, or on the one named. */
  async again(tabId: string, connectionId: string, one?: Answer): Promise<ManyRun | undefined> {
    const last = this.runs.get(tabPlace(connectionId, tabId));
    if (!last || last.status === "running") {
      return undefined;
    }
    const again = new Set(one ? [one] : lacking(last.answers));
    const at = last.answers.flatMap((a, i) => (again.has(a) ? [i] : []));
    if (at.length === 0) {
      return undefined;
    }
    const run: ManyRun = {
      ...last,
      queryId: crypto.randomUUID(),
      status: "running",
      answers: last.answers.map((a) => (again.has(a) ? waiting(a) : a)),
      startedAt: Date.now(),
      error: undefined,
    };
    const ran = await this.stream(connectionId, run, at);
    return "kind" in ran ? undefined : ran;
  }

  async cancel(tabId: string, connectionId: string): Promise<void> {
    const run = this.runs.get(tabPlace(connectionId, tabId));
    if (run?.status !== "running") {
      return;
    }
    try {
      await client.cancelQuery({ connectionId, queryId: run.queryId });
    } catch {
      // The run may have ended in the meantime.
    }
  }

  /** stream runs on the answers at the places given, and returns once each has ended. */
  private async stream(
    connectionId: string,
    first: ManyRun,
    at: number[],
  ): Promise<ManyRun | Refused> {
    const { place, queryId } = first;
    const before = this.runs.get(place);
    this.streams.get(place)?.abort();
    const stream = new AbortController();
    this.streams.set(place, stream);
    let run = first;
    const update = (patch: Partial<ManyRun>, immediate = false) => {
      run = { ...run, ...patch };
      // A tab closed, or run again, has no use for what this stream still says.
      if (this.streams.get(place) === stream) {
        this.set(run, immediate);
      }
    };
    /** patch changes one answer. merge lines the columns up again, where the answer's own came or went. */
    const patch = (target: number, change: Partial<Answer>, merge = false) => {
      const answers = run.answers.map((a, i) => (i === at[target] ? { ...a, ...change } : a));
      if (!merge) {
        update({ answers });
        return;
      }
      const merged = mergeColumns(answers);
      if (change.rows && sameColumns(merged.columns, run.columns)) {
        run.rows.hold(answers, merged);
        update({ answers });
        return;
      }
      update({ answers, columns: merged.columns, rows: new ManyRows(answers, merged) });
    };
    update({}, true);
    const started = Date.now();
    try {
      const request = {
        connectionId,
        queryId,
        sql: run.sql,
        cursor: run.cursor,
        parameters: run.asWritten ? [] : requested(run.parameters),
        asWritten: run.asWritten,
        targets: at.map((i) => ({
          savedName: run.answers[i]!.ref.connection,
          database: run.answers[i]!.ref.database,
        })),
        shares: run.answers.length,
      };
      for await (const { target, event } of client.runOnMany(request, { signal: stream.signal })) {
        switch (event.case) {
          case "started":
            update({ statement: { offset: event.value.offset, length: event.value.length } });
            break;
          case "opening":
            patch(target, { state: event.value.secretAsked ? "asking" : "running" });
            break;
          case "running":
            patch(target, { state: "running" });
            break;
          case "columns": {
            const { columns } = event.value;
            patch(target, { columns, rows: new ResultRows(columns.length) }, true);
            break;
          }
          case "rows":
            run.answers[at[target]!]?.rows?.append(event.value.rows);
            update({});
            break;
          case "done": {
            const { cutShort: cut, durationMillis: durationMs } = event.value;
            patch(target, { state: "done", cut, durationMs });
            break;
          }
          case "failed": {
            const { reason, error } = event.value;
            const state = states[reason];
            patch(target, { state, error, columns: [], rows: undefined }, true);
            break;
          }
          case "finished":
            update(
              {
                status: event.value.cancelled ? "cancelled" : "done",
                durationMs: event.value.durationMillis,
              },
              true,
            );
            break;
        }
      }
      if (run.status === "running") {
        throw new Error("The run ended without saying how.");
      }
    } catch (err) {
      const refused = run.statement ? undefined : refusalOf(err, run.startedAt);
      if (refused) {
        if (this.streams.get(place) === stream) {
          if (before) {
            this.set(before, true);
          } else {
            this.runs.delete(place);
            this.notify(place);
          }
        }
        return refused;
      }
      const answers = run.answers.map((a) =>
        ["waiting", "asking", "running"].includes(a.state)
          ? { ...a, state: "cancelled" as const, columns: [], rows: undefined }
          : a,
      );
      const merged = mergeColumns(answers);
      update(
        {
          status: "done",
          error: errorMessage(err),
          durationMs: BigInt(Date.now() - started),
          answers,
          columns: merged.columns,
          rows: new ManyRows(answers, merged),
        },
        true,
      );
    }
    return run;
  }

  private set(run: ManyRun, immediate: boolean): void {
    const { place } = run;
    this.runs.set(place, run);
    if (immediate) {
      this.pending.delete(place);
      this.draw(place);
    } else if (!this.pending.has(place)) {
      this.pending.add(place);
      requestAnimationFrame(() => {
        if (this.pending.delete(place)) {
          this.draw(place);
        }
      });
    }
  }

  /** draw counts the rows that came since the last time, once a frame however many batches brought them. */
  private draw(place: TabPlace): void {
    const run = this.runs.get(place);
    if (run) {
      this.runs.set(place, { ...run, kept: run.rows.take() });
      this.notify(place);
    }
  }

  private notify(place: TabPlace): void {
    for (const listener of this.listeners.get(place) ?? []) {
      listener();
    }
  }
}

export const manyRuns = new ManyRunStore();

export function useManyRun(place: TabPlace): ManyRun | undefined {
  return useSyncExternalStore(
    (listener) => manyRuns.subscribe(place, listener),
    () => manyRuns.get(place),
    () => undefined,
  );
}
