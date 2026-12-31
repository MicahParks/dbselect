import { useSyncExternalStore } from "react";

import type { RunIndexReportResponse } from "~/gen/dbselect/v1/dbselect_service_pb";
import {
  IndexStatementForm,
  type IndexReport,
  type IndexReportProgress,
  type QueryStatistics,
} from "~/gen/dbselect/v1/index_report_pb";
import { client } from "~/lib/api";
import { listenerSet } from "~/lib/listeners";
import { follow, reducer, running, type Lifecycle } from "~/tools/lifecycle";
import type { Sort } from "./model";

/** Run is one reading of a report. */
export interface Run extends Lifecycle {
  progress?: IndexReportProgress;
  report?: IndexReport;
}

const idle: Run = { phase: "idle", startTime: 0, endTime: 0 };

const reduceRun = reducer<Run, RunIndexReportResponse>({
  idle,
  told: (run, events) => {
    let next = run;
    for (const { event } of events) {
      if (event.case === "progress") {
        next = { ...next, progress: event.value };
      } else if (event.case === "report") {
        next = { ...next, report: event.value };
      }
    }
    return next;
  },
  clean: (run) => run.report !== undefined,
});

/** Measuring is Measure now: under way, what it found, or what stopped it. */
interface Measuring {
  busy: boolean;
  found?: QueryStatistics;
  error?: unknown;
}

/**
 * ReportState is one connection's report as the customer left it. It is held in memory alone: it holds the text of
 * the server's statements, which is the customer's data.
 */
export interface ReportState {
  /** schemas are the ones to read, undefined until the customer picks: every one of the user's. */
  schemas?: readonly string[];
  replicas: readonly string[];
  run: Run;
  /** report is the last one read whole, which stays while another is read. */
  report?: IndexReport;
  checked: ReadonlySet<string>;
  /** hidden are the findings put away, kept over a run again. */
  hidden: ReadonlySet<string>;
  showHidden: boolean;
  /** opened are the findings whose statements are shown. */
  opened: ReadonlySet<string>;
  form: IndexStatementForm;
  needle: string;
  sort: Sort;
  /** withText are the statements whose text goes in the file. */
  withText: ReadonlySet<string>;
  measuring: Measuring;
}

const none: ReadonlySet<string> = new Set();

const initial: ReportState = {
  replicas: [],
  run: idle,
  checked: none,
  hidden: none,
  showHidden: false,
  opened: none,
  form: IndexStatementForm.PLAIN,
  needle: "",
  sort: { key: "total", down: true },
  withText: none,
  measuring: { busy: false },
};

/** toggled is a set with one thing put in or taken out. */
export function toggled(set: ReadonlySet<string>, key: string, on: boolean): ReadonlySet<string> {
  const next = new Set(set);
  if (on) {
    next.add(key);
  } else {
    next.delete(key);
  }
  return next;
}

/**
 * ReportStore is one connection's report and what runs for it. It lives outside the screen that draws it, so a run
 * goes on while another tab is shown, and coming back finds the report and its boxes as they were left.
 */
export class ReportStore {
  private state = initial;
  private listeners = listenerSet();
  private reading: AbortController | undefined;
  private measuring: AbortController | undefined;

  constructor(private readonly connectionId: string) {}

  subscribe = this.listeners.subscribe;

  snapshot = (): ReportState => this.state;

  set(change: Partial<ReportState>): void {
    this.state = { ...this.state, ...change };
    this.listeners.notify();
  }

  /** start reads the report. It runs only when the customer asks. */
  start(schemas: readonly string[], done: (run: Run) => void): void {
    if (running(this.state.run)) {
      return;
    }
    const stop = new AbortController();
    this.reading = stop;
    this.set({ run: reduceRun(this.state.run, { type: "start", time: Date.now() }) });
    follow(
      client.runIndexReport(
        {
          connectionId: this.connectionId,
          schemas: [...schemas],
          replicas: [...this.state.replicas],
        },
        { signal: stop.signal },
      ),
      (events) => {
        if (this.reading === stop) {
          this.set({ run: reduceRun(this.state.run, { type: "events", events }) });
        }
      },
      (error) => {
        if (this.reading !== stop) {
          return;
        }
        this.reading = undefined;
        const run = reduceRun(this.state.run, {
          type: "closed",
          time: Date.now(),
          cancelled: stop.signal.aborted,
          error,
        });
        this.set({
          run,
          ...(run.phase === "done"
            ? {
                report: run.report,
                checked: none,
                opened: none,
                withText: none,
                measuring: { busy: this.state.measuring.busy },
              }
            : {}),
        });
        done(run);
      },
    );
  }

  /** cancel stops a run by closing its stream, which is how the server is told. */
  cancel(): void {
    this.set({ run: reduceRun(this.state.run, { type: "cancelling" }) });
    this.reading?.abort();
  }

  /** measure reads the statements' counters twice, a minute apart, and keeps what ran between. */
  async measure(): Promise<void> {
    if (this.measuring) {
      return;
    }
    const stop = new AbortController();
    this.measuring = stop;
    this.set({ measuring: { ...this.state.measuring, busy: true, error: undefined } });
    try {
      const { queries } = await client.measureQueries(
        { connectionId: this.connectionId },
        { signal: stop.signal },
      );
      this.set({ measuring: { busy: false, found: queries }, withText: none });
    } catch (error) {
      this.set({
        measuring: {
          busy: false,
          found: this.state.measuring.found,
          error: stop.signal.aborted ? undefined : error,
        },
      });
    } finally {
      this.measuring = undefined;
    }
  }

  stopMeasuring(): void {
    this.measuring?.abort();
  }

  /** release stops what runs. */
  release(): void {
    this.reading?.abort();
    this.reading = undefined;
    this.measuring?.abort();
  }
}

const stores = new Map<string, ReportStore>();

/** reportStore is a connection's report, made when it is first asked for. */
export function reportStore(connectionId: string): ReportStore {
  let found = stores.get(connectionId);
  if (!found) {
    found = new ReportStore(connectionId);
    stores.set(connectionId, found);
  }
  return found;
}

/** forgetReport lets go of a closed connection's report. */
export function forgetReport(connectionId: string): void {
  stores.get(connectionId)?.release();
  stores.delete(connectionId);
}

export function useReport(store: ReportStore): ReportState {
  return useSyncExternalStore(store.subscribe, store.snapshot, store.snapshot);
}
