import { useSyncExternalStore } from "react";

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import {
  ConversionCheckSchema,
  type ConversionCheck,
  type ConversionDone,
  type ConversionPlan,
  type ConversionProof,
  type ConversionProofDone,
  type ConversionStage,
  type ConversionTable,
  type ConvertedTable,
} from "~/gen/dbselect/v1/convert_pb";
import type { SchemaRefSchema } from "~/gen/dbselect/v1/schema_compare_pb";
import { client, errorMessage } from "~/lib/api";
import { listenerSet } from "~/lib/listeners";
import { invalidateCatalog } from "~/lib/session";
import { follow } from "~/tools/lifecycle";
import { made, merged, specsOf, toDecide, type Edits } from "./model";

type SchemaRef = MessageInitShape<typeof SchemaRefSchema>;

/** Sides are the schema a conversion reads and the one it writes. */
export interface Sides {
  source: SchemaRef;
  target: SchemaRef;
}

export type View = "plan" | "run" | "proof";

/** Checking is the values of the plan's tables being read. */
interface Checking {
  going: boolean;
  /** names are the tables read in this round, and read how many of them are. */
  names: readonly string[];
  read: number;
  /** table is the one being read now, and rows how many of it are. */
  table: string;
  rows: bigint;
}

/** Going is how far a table is while the conversion is at it. */
export interface Going {
  stage: ConversionStage;
  rows: bigint;
}

/** Run is one conversion: the plan it runs, how far each table is, and what was made once it ends. */
export interface Run {
  phase: "idle" | "running" | "cancelling" | "done";
  id: string;
  plan: ConversionPlan | undefined;
  going: Readonly<Record<number, Going>>;
  tables: Readonly<Record<number, ConvertedTable>>;
  done: ConversionDone | undefined;
  /** error is what closed the stream before it said how the conversion ended. */
  error: unknown;
  startTime: number;
  endTime: number;
  /** dropped are the tables it made that were dropped again, by place. */
  dropped: readonly number[];
  /** cut are the tables a cancel found unfinished, by place: what ended them is the cancel, not a failure. */
  cut: readonly number[];
}

/** Proof is the converted tables read again on both sides and compared. */
interface Proof {
  phase: "idle" | "running" | "done" | "failed";
  reading: Readonly<Record<number, { sourceRows: bigint; targetRows: bigint }>>;
  proofs: Readonly<Record<number, ConversionProof>>;
  done: ConversionProofDone | undefined;
  error: unknown;
}

/** ConvertState is one conversion as the customer left it. It is held in memory alone. */
export interface ConvertState {
  view: View;
  /** listed is every table of the source, each as it was last planned. */
  listed: readonly ConversionTable[] | undefined;
  /** plan is of the checked tables; nothing while none is checked or the first is not read yet. */
  plan: ConversionPlan | undefined;
  planning: boolean;
  planError: unknown;
  edits: Edits;
  unchecked: readonly string[];
  exactNames: boolean;
  compareAfter: boolean;
  folds: readonly string[];
  needle: string;
  /** checks are what each table's values say of its plan, by its source's name. */
  checks: Readonly<Record<string, ConversionCheck>>;
  checking: Checking;
  /** said is the check's end, for assistive technology. */
  said: string;
  run: Run;
  proof: Proof;
}

const idleChecking: Checking = { going: false, names: [], read: 0, table: "", rows: 0n };

const idleRun: Run = {
  phase: "idle",
  id: "",
  plan: undefined,
  going: {},
  tables: {},
  done: undefined,
  error: undefined,
  startTime: 0,
  endTime: 0,
  dropped: [],
  cut: [],
};

const idleProof: Proof = {
  phase: "idle",
  reading: {},
  proofs: {},
  done: undefined,
  error: undefined,
};

const initial: ConvertState = {
  view: "plan",
  listed: undefined,
  plan: undefined,
  planning: false,
  planError: undefined,
  edits: {},
  unchecked: [],
  exactNames: false,
  compareAfter: true,
  folds: [],
  needle: "",
  checks: {},
  checking: idleChecking,
  said: "",
  run: idleRun,
  proof: idleProof,
};

/** PLAN_WAIT is how long a change waits for the next before the plan is asked for again, in milliseconds. */
const PLAN_WAIT = 350;

function sameSides(a: Sides | undefined, b: Sides): boolean {
  return (
    a !== undefined &&
    a.source.connectionId === b.source.connectionId &&
    a.source.schema === b.source.schema &&
    a.target.connectionId === b.target.connectionId &&
    a.target.schema === b.target.schema
  );
}

/** decisionsOf counts what is still to decide in the checked tables. */
export function decisionsOf(state: ConvertState): number {
  return (state.plan?.tables ?? []).reduce(
    (sum, t) => sum + toDecide(t, state.checks[t.source], state.edits[t.source]),
    0,
  );
}

/** converting reports a run that has not ended. */
export function converting(run: Run): boolean {
  return run.phase === "running" || run.phase === "cancelling";
}

/**
 * Conversion is one conversion and what runs for it. It lives outside the screen that draws it, so a check or a
 * run under way goes on while another tab is shown.
 */
export class Conversion {
  private state = initial;
  private listeners = listenerSet();
  private sides: Sides | undefined;
  private planTimer: ReturnType<typeof setTimeout> | undefined;
  private planStop: AbortController | undefined;
  private checkStop: AbortController | undefined;
  private runStop: AbortController | undefined;
  private proofStop: AbortController | undefined;
  private askFirst = (event: BeforeUnloadEvent) => event.preventDefault();

  subscribe = this.listeners.subscribe;

  snapshot = (): ConvertState => this.state;

  set(change: Partial<ConvertState>): void {
    this.state = { ...this.state, ...change };
    this.listeners.notify();
  }

  /** open reads the source's tables, unless these are the sides already held. only checks those tables alone. */
  open(sides: Sides, only?: readonly string[]): void {
    if (sameSides(this.sides, sides)) {
      return;
    }
    this.release();
    this.sides = sides;
    this.state = initial;
    this.list(only);
  }

  /** list plans every table of the source, which is how they are listed. */
  list(only?: readonly string[]): void {
    const { sides } = this;
    if (!sides) {
      return;
    }
    clearTimeout(this.planTimer);
    this.planStop?.abort();
    this.checkStop?.abort();
    const stop = new AbortController();
    this.planStop = stop;
    this.set({ planning: true, planError: undefined, checks: {}, said: "" });
    client
      .planConversion({ ...sides, exactNames: this.state.exactNames }, { signal: stop.signal })
      .then(({ plan }) => {
        if (this.planStop !== stop) {
          return;
        }
        const listed = plan?.tables ?? [];
        const names = new Set(listed.map((t) => t.source));
        const unchecked = only
          ? listed.flatMap((t) => (only.includes(t.source) ? [] : [t.source]))
          : this.state.unchecked.filter((name) => names.has(name));
        this.set({ listed, plan, unchecked });
        // The plan of every table is not the plan of some, nor of tables with choices made.
        if (unchecked.length > 0 || Object.keys(this.state.edits).length > 0) {
          this.plan();
        } else {
          this.set({ planning: false });
        }
      })
      .catch((error: unknown) => {
        if (this.planStop === stop) {
          this.set({ planning: false, planError: error });
        }
      });
  }

  /** change takes what the customer chose and plans again once they pause. */
  change(change: Partial<ConvertState>): void {
    this.set({ ...change, planning: true });
    clearTimeout(this.planTimer);
    this.planTimer = setTimeout(() => this.plan(), PLAN_WAIT);
  }

  /** unchecking is the checks without one table's: its plan has changed under what its values said. */
  unchecking(table: string): Readonly<Record<string, ConversionCheck>> {
    const { [table]: _, ...rest } = this.state.checks;
    return rest;
  }

  private specs() {
    const { listed, unchecked, edits } = this.state;
    return specsOf(listed ?? [], unchecked, edits);
  }

  private plan(): void {
    const { sides } = this;
    if (!sides) {
      return;
    }
    // A choice made before the tables are listed waits for them: the listing plans with it.
    if (this.state.listed === undefined) {
      this.list();
      return;
    }
    clearTimeout(this.planTimer);
    this.planStop?.abort();
    const tables = this.specs();
    // A request that names no table plans every table, which is not what no table checked asks for.
    if (tables.length === 0) {
      this.planStop = undefined;
      this.set({ plan: undefined, planning: false, planError: undefined });
      return;
    }
    const stop = new AbortController();
    this.planStop = stop;
    this.set({ planning: true });
    client
      .planConversion(
        { ...sides, tables, exactNames: this.state.exactNames },
        { signal: stop.signal },
      )
      .then(({ plan }) => {
        if (this.planStop === stop) {
          this.set({
            plan,
            listed: merged(this.state.listed ?? [], plan?.tables ?? []),
            planning: false,
            planError: undefined,
          });
        }
      })
      .catch((error: unknown) => {
        if (this.planStop === stop) {
          this.set({ planning: false, planError: error });
        }
      });
  }

  /** check reads the values of the planned tables not read yet, or of one table again. */
  check(only?: string): void {
    const { sides } = this;
    const { plan, planning, checks } = this.state;
    if (!sides || !plan || planning || this.checkStop) {
      return;
    }
    const names = plan.tables.map((t) => t.source);
    const places = names.flatMap((name, place) =>
      (only === undefined ? checks[name] === undefined || checks[name].error !== "" : name === only)
        ? [place]
        : [],
    );
    if (places.length === 0) {
      return;
    }
    const stop = new AbortController();
    this.checkStop = stop;
    const round = places.map((place) => names[place]!);
    this.set({
      checking: { going: true, names: round, read: 0, table: round[0]!, rows: 0n },
      checks: Object.fromEntries(Object.entries(checks).filter(([name]) => !round.includes(name))),
      said: "",
    });
    follow(
      client.checkConversion(
        { ...sides, tables: this.specs(), exactNames: this.state.exactNames, checked: places },
        { signal: stop.signal },
      ),
      (events) => {
        if (this.checkStop !== stop) {
          return;
        }
        let { checking } = this.state;
        const found = { ...this.state.checks };
        for (const { event } of events) {
          if (event.case === "progress") {
            const table = names[event.value.table] ?? "";
            checking = { ...checking, table, rows: event.value.rows };
          } else if (event.case === "check") {
            const table = names[event.value.table];
            if (table !== undefined) {
              found[table] = event.value;
              const read = checking.read + 1;
              checking = { ...checking, read, table: round[read] ?? "", rows: 0n };
            }
          }
        }
        this.set({ checking, checks: found });
      },
      (error) => {
        if (this.checkStop !== stop) {
          return;
        }
        this.checkStop = undefined;
        const read = this.state.checking.read;
        // A check that ended early leaves its tables as not read, each with why.
        const failed =
          error !== undefined && !stop.signal.aborted
            ? Object.fromEntries(
                round
                  .filter((name) => this.state.checks[name] === undefined)
                  .map((name) => [
                    name,
                    create(ConversionCheckSchema, { error: errorMessage(error) }),
                  ]),
              )
            : {};
        this.set({
          checking: idleChecking,
          checks: { ...this.state.checks, ...failed },
          said: stop.signal.aborted ? "" : `Checked ${read} of ${round.length} tables.`,
        });
      },
    );
  }

  stopChecking(): void {
    this.checkStop?.abort();
  }

  /** convert runs the plan. confirmed is the customer's yes on a connection that asks before a write. */
  convert(confirmed: boolean): void {
    const { sides } = this;
    if (!sides || this.runStop) {
      return;
    }
    const stop = new AbortController();
    this.runStop = stop;
    this.proofStop?.abort();
    window.addEventListener("beforeunload", this.askFirst);
    const start = Date.now();
    this.set({
      view: "run",
      run: {
        ...idleRun,
        phase: "running",
        plan: this.state.plan,
        startTime: start,
        endTime: start,
      },
      proof: idleProof,
    });
    follow(
      client.convertDatabase(
        {
          ...sides,
          tables: this.specs(),
          exactNames: this.state.exactNames,
          writesConfirmed: confirmed,
        },
        { signal: stop.signal },
      ),
      (events) => {
        if (this.runStop !== stop) {
          return;
        }
        let { run } = this.state;
        for (const { event } of events) {
          switch (event.case) {
            case "started":
              run = { ...run, id: event.value.conversionId, plan: event.value.plan ?? run.plan };
              break;
            case "progress":
              run = {
                ...run,
                going: {
                  ...run.going,
                  [event.value.table]: { stage: event.value.stage, rows: event.value.rows },
                },
              };
              break;
            case "table":
              run = { ...run, tables: { ...run.tables, [event.value.table]: event.value } };
              break;
            case "done":
              run = {
                ...run,
                done: event.value,
                tables: {
                  ...run.tables,
                  ...Object.fromEntries(event.value.tables.map((t) => [t.table, t])),
                },
              };
              break;
          }
        }
        this.set({ run });
      },
      (error) => {
        window.removeEventListener("beforeunload", this.askFirst);
        if (this.runStop !== stop) {
          return;
        }
        this.runStop = undefined;
        const run: Run = {
          ...this.state.run,
          phase: "done",
          endTime: Date.now(),
          error: this.state.run.done
            ? undefined
            : (error ?? new Error("The conversion's stream closed.")),
        };
        const { done } = run;
        const whole = done !== undefined && !done.canceled && done.error === "";
        const now = madeIn(run);
        const some = now.length > 0;
        // A table that was made is not converted twice: its name is taken now, by itself.
        this.set({
          run,
          view: whole && some ? "proof" : "run",
          unchecked: [...new Set([...this.state.unchecked, ...now])],
        });
        this.plan();
        void invalidateCatalog(sides.target.connectionId ?? "");
        if (whole && some && this.state.compareAfter) {
          this.prove();
        }
      },
    );
  }

  /** cancel asks the server to stop, and goes on reading the stream to its end, which says what was made. */
  cancel(): void {
    const { run } = this.state;
    if (run.phase !== "running") {
      return;
    }
    const cut = Object.keys(run.going)
      .map(Number)
      .filter((place) => !run.tables[place]);
    this.set({ run: { ...run, phase: "cancelling", cut } });
    if (run.id === "") {
      this.runStop?.abort();
      return;
    }
    client.cancelConversion({ conversionId: run.id }).catch(() => this.runStop?.abort());
  }

  /** prove reads both sides of the converted tables again and compares every row. */
  prove(): void {
    const { id } = this.state.run;
    if (id === "") {
      return;
    }
    this.proofStop?.abort();
    const stop = new AbortController();
    this.proofStop = stop;
    this.set({ proof: { ...idleProof, phase: "running" } });
    follow(
      client.proveConversion({ conversionId: id }, { signal: stop.signal }),
      (events) => {
        if (this.proofStop !== stop) {
          return;
        }
        let { proof } = this.state;
        for (const { event } of events) {
          if (event.case === "progress") {
            const { table, sourceRows, targetRows } = event.value;
            proof = {
              ...proof,
              reading: { ...proof.reading, [table]: { sourceRows, targetRows } },
            };
          } else if (event.case === "proof") {
            proof = { ...proof, proofs: { ...proof.proofs, [event.value.table]: event.value } };
          } else if (event.case === "done") {
            proof = { ...proof, done: event.value };
          }
        }
        this.set({ proof });
      },
      (error) => {
        if (this.proofStop !== stop) {
          return;
        }
        this.proofStop = undefined;
        const { proof } = this.state;
        this.set({
          proof:
            error === undefined && proof.done
              ? { ...proof, phase: "done" }
              : stop.signal.aborted
                ? idleProof
                : {
                    ...proof,
                    phase: "failed",
                    error: error ?? new Error("The compare ended early."),
                  },
        });
      },
    );
  }

  stopProving(): void {
    this.proofStop?.abort();
  }

  /** drop drops the tables this conversion made, and no other. */
  async drop(confirmed: boolean): Promise<void> {
    const { run } = this.state;
    const tables = createdIn(run);
    await client.dropConvertedTables({
      conversionId: run.id,
      tables,
      writesConfirmed: confirmed,
    });
    this.proofStop?.abort();
    const gone = new Set(tables.map((place) => run.plan?.tables[place]?.source));
    this.set({
      run: { ...this.state.run, dropped: [...run.dropped, ...tables] },
      proof: idleProof,
      view: "run",
      // What was dropped is to convert again, as it was before the run.
      unchecked: this.state.unchecked.filter((name) => !gone.has(name)),
    });
    this.plan();
    void invalidateCatalog(this.sides?.target.connectionId ?? "");
  }

  /** report writes what the conversion made, left behind, and proved to a file, and answers its path. */
  async report(path: string, overwrite: boolean): Promise<string> {
    const written = await client.writeConversionReport({
      conversionId: this.state.run.id,
      path,
      overwrite,
    });
    return written.path;
  }

  /** rest goes back to the plan with only the tables the run did not make checked. */
  rest(): void {
    const { run, listed } = this.state;
    const names = (run.plan?.tables ?? []).map((t) => t.source);
    const left = new Set(names.filter((_, place) => !made(run.tables[place])));
    this.set({ view: "plan" });
    this.change({
      unchecked: (listed ?? []).flatMap((t) => (left.has(t.source) ? [] : [t.source])),
    });
  }

  get running(): boolean {
    return this.runStop !== undefined;
  }

  /** reads are the two schemas the conversion is of, once it has been opened. */
  get reads(): Sides | undefined {
    return this.sides;
  }

  /** release stops what runs. Closing a conversion's stream stops it as a cancel does. */
  release(): void {
    clearTimeout(this.planTimer);
    this.planStop?.abort();
    this.planStop = undefined;
    this.checkStop?.abort();
    this.checkStop = undefined;
    this.runStop?.abort();
    this.runStop = undefined;
    this.proofStop?.abort();
    this.proofStop = undefined;
    window.removeEventListener("beforeunload", this.askFirst);
  }
}

/** madeIn are the source's tables a run made whole that are in the target still. */
export function madeIn(run: Run): string[] {
  return (run.plan?.tables ?? []).flatMap((t, place) =>
    made(run.tables[place]) && !run.dropped.includes(place) ? [t.source] : [],
  );
}

/** createdIn are the places of the tables a run made that are in the target still. */
export function createdIn(run: Run): number[] {
  return Object.values(run.tables)
    .filter((t) => t.created && !run.dropped.includes(t.table))
    .map((t) => t.table);
}

const stores = new Map<string, Conversion>();

/** placeOf names a conversion in memory: its target's workspace and its tab. */
export function placeOf(connectionId: string, tabId: string): string {
  return `${connectionId}\n${tabId}`;
}

/** conversion is a place's conversion, made when it is first asked for. */
export function conversion(place: string): Conversion {
  let found = stores.get(place);
  if (!found) {
    found = new Conversion();
    stores.set(place, found);
  }
  return found;
}

function touches(store: Conversion, connectionId: string): boolean {
  const sides = store.reads;
  return sides?.source.connectionId === connectionId || sides?.target.connectionId === connectionId;
}

function forget(gone: (place: string, store: Conversion) => boolean): void {
  for (const [place, store] of stores) {
    if (gone(place, store)) {
      store.release();
      stores.delete(place);
    }
  }
}

/** forgetConversion lets go of a closed tab's conversion, stopping what it runs. */
export function forgetConversion(connectionId: string, tabId: string): void {
  forget((place) => place === placeOf(connectionId, tabId));
}

/** forgetConversions lets go of the conversions that read or write a closed connection. */
export function forgetConversions(connectionId: string): void {
  forget((place, store) => place.startsWith(`${connectionId}\n`) || touches(store, connectionId));
}

/**
 * convertingIn reports a conversion under way in one tab of a workspace, or with no tab named one that reads or
 * writes the connection, whichever workspace its tab is in.
 */
export function convertingIn(connectionId: string, tabId?: string): boolean {
  return [...stores].some(
    ([place, store]) =>
      store.running &&
      (tabId === undefined
        ? place.startsWith(`${connectionId}\n`) || touches(store, connectionId)
        : place === placeOf(connectionId, tabId)),
  );
}

export function useConvertState(store: Conversion): ConvertState {
  return useSyncExternalStore(store.subscribe, store.snapshot, store.snapshot);
}
