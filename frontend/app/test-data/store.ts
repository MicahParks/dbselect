import { useSyncExternalStore } from "react";

import type { TestDataPlan, TestDataTable } from "~/gen/dbselect/v1/test_data_pb";
import { client } from "~/lib/api";
import { listenerSet } from "~/lib/listeners";
import { invalidateCatalog } from "~/lib/session";
import { follow } from "~/tools/lifecycle";
import {
  changedSince,
  fitted,
  isChecked,
  newSeed,
  readRecipe,
  sent,
  withChecked,
  type Changed,
  type Recipe,
} from "./model";
import { filling, idleRun, outcomeOf, told, type Run } from "./run";

/** Place is the schema a plan is of. */
interface Place {
  connectionId: string;
  schema: string;
}

/** Saving is the rows being written to a file as SQL. */
interface Saving {
  path: string;
  /** table is the place of the one being written in the plan's order, and rows how many of it are. */
  table: number;
  rows: number;
}

/** Written is a file of SQL once it is whole, or why it is not. */
export type Written = { path: string; rows: number } | { error: unknown };

export interface TestDataState {
  view: "plan" | "fill";
  recipe: Recipe;
  plan: TestDataPlan | undefined;
  planning: boolean;
  planError: unknown;
  /** changed is how the schema differs from the plan it was last seen by, until that is read. */
  changed: Changed | undefined;
  /** redrawn are the columns whose samples are being made again, by keyOf, and all is every one of them. */
  redrawn: readonly string[] | "all";
  folds: readonly string[];
  /** goTo is a table to bring into sight once it is listed. */
  goTo: string;
  /** found are the tables the filter opened, for a column of theirs it names. */
  found: readonly string[];
  /** settings are the columns whose settings line is open, by keyOf. */
  settings: readonly string[];
  /** rows are the tables whose sample rows are shown. */
  rows: readonly string[];
  needle: string;
  /** look shows only what cannot be filled, holds a check that was not read, or was changed by hand. */
  look: boolean;
  /** asking is the last question before a fill. */
  asking: boolean;
  /** said is what the last change did, for assistive technology. */
  said: string;
  run: Run;
  /** counted are the rows of each table read again after a connection was lost, by its name. */
  counted: Readonly<Record<string, TestDataTable>> | undefined;
  counting: boolean;
  countError: unknown;
  saving: Saving | undefined;
}

/** keyOf names a column of a schema. */
export function keyOf(table: string, column: string): string {
  return JSON.stringify([table, column]);
}

/** PLAN_WAIT is how long a change waits for the next before its samples are asked for, in milliseconds. */
const PLAN_WAIT = 300;

/** FRESH is how long a schema is taken to be as it was read, in milliseconds. */
const FRESH = 60_000;

function initial(): TestDataState {
  return {
    view: "plan",
    recipe: { seed: newSeed(), today: "", tables: {} },
    plan: undefined,
    planning: false,
    planError: undefined,
    changed: undefined,
    redrawn: "all",
    folds: [],
    goTo: "",
    found: [],
    settings: [],
    rows: [],
    needle: "",
    look: false,
    asking: false,
    said: "",
    run: idleRun,
    counted: undefined,
    counting: false,
    countError: undefined,
    saving: undefined,
  };
}

/**
 * TestData is one schema's plan of made-up rows, and the fill of it. It lives outside the screen that draws it, so a
 * fill under way goes on while another tab is shown.
 */
export class TestData {
  private state = initial();
  private listeners = listenerSet();
  private place: Place | undefined;
  private keep: (recipe: string) => void = () => {};
  /** alone is the one table the plan was opened for, until the tables are listed. */
  private alone: string | undefined;
  private stale = true;
  private readAt = 0;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private planStop: AbortController | undefined;
  private runStop: AbortController | undefined;
  private saveStop: AbortController | undefined;
  private askFirst = (event: BeforeUnloadEvent) => event.preventDefault();

  subscribe = this.listeners.subscribe;

  snapshot = (): TestDataState => this.state;

  set(change: Partial<TestDataState>): void {
    this.state = { ...this.state, ...change };
    this.listeners.notify();
  }

  /**
   * open shows a schema's plan: the recipe its tab kept, or every table that can be filled. table checks that one
   * alone, its fold open. A schema read a while ago is read again.
   */
  open(place: Place, kept: string | undefined, keep: (recipe: string) => void, table?: string) {
    this.keep = keep;
    this.alone = table ?? this.alone;
    if (!this.place) {
      this.place = place;
      this.state = { ...this.state, recipe: readRecipe(kept) ?? this.state.recipe };
      void this.ask();
      return;
    }
    if (table !== undefined && !filling(this.state.run)) {
      this.set({ view: "plan" });
      this.reload();
    } else if (Date.now() - this.readAt > FRESH && !this.state.planning && !this.busy) {
      this.reload();
    }
  }

  /** reload reads the schema and its counts again, then plans what still fits. */
  reload(): void {
    this.stale = true;
    void this.ask();
  }

  /** edit takes a change of the recipe and plans again once the customer pauses. */
  edit(recipe: Recipe, { said = "", redrawn }: { said?: string; redrawn?: string[] | "all" } = {}) {
    const before = this.state.redrawn;
    this.choose(recipe);
    this.set({
      planning: true,
      said,
      redrawn:
        redrawn === "all" || before === "all"
          ? "all"
          : [...new Set([...before, ...(redrawn ?? [])])],
    });
    this.soon(PLAN_WAIT);
  }

  /** toggle opens or shuts a table's fold. */
  toggle(table: string): void {
    const { folds, found } = this.state;
    if (folds.includes(table) || found.includes(table)) {
      const others = (names: readonly string[]) => names.filter((name) => name !== table);
      this.set({ folds: others(folds), found: others(found) });
      return;
    }
    this.unfold({ folds: [...folds, table] }, 0);
  }

  /** find filters the tables, and opens each one a column of which it names. */
  find(needle: string, found: readonly string[]): void {
    this.unfold({ needle, found }, PLAN_WAIT);
  }

  /** unfold opens tables, and asks for the samples of those that have none yet. */
  unfold(change: Pick<Partial<TestDataState>, "folds" | "found" | "needle" | "look">, wait = 0) {
    this.set(change);
    const { plan } = this.state;
    const bare = this.sampled().some(
      (name) => !plan?.tables.some((t) => t.name === name && t.sampleRows.length > 0),
    );
    if (bare) {
      this.set({ planning: true });
      this.soon(wait);
    }
  }

  /** sampled are the tables whose first rows are shown. */
  private sampled(): string[] {
    const { folds, found, recipe } = this.state;
    return [...new Set([...folds, ...found])].filter((name) => isChecked(recipe, name));
  }

  private soon(wait: number): void {
    clearTimeout(this.timer);
    this.planStop?.abort();
    this.planStop = undefined;
    this.timer = setTimeout(() => void this.ask(), wait);
  }

  private choose(recipe: Recipe): void {
    this.state = { ...this.state, recipe };
    this.keep(JSON.stringify(recipe));
  }

  /** ask plans the recipe, its tables listed first where what is known of them is old. */
  private async ask(): Promise<void> {
    const { place } = this;
    if (!place) {
      return;
    }
    clearTimeout(this.timer);
    this.planStop?.abort();
    const stop = new AbortController();
    this.planStop = stop;
    this.set({ planning: true });
    try {
      if (this.stale) {
        await this.list(place, stop);
      }
      if (this.planStop !== stop) {
        return;
      }
      const { recipe } = this.state;
      const { plan } = await client.planTestData(
        { ...place, recipe: sent(recipe), sampled: this.sampled() },
        { signal: stop.signal },
      );
      if (this.planStop !== stop) {
        return;
      }
      if (plan && plan.today !== recipe.today) {
        this.choose({ ...recipe, today: plan.today });
      }
      this.set({ plan, planning: false, planError: undefined, redrawn: [] });
    } catch (error) {
      if (this.planStop === stop) {
        this.set({ planning: false, planError: error });
      }
    }
  }

  private async list(place: Place, stop: AbortController): Promise<void> {
    const { seed, today } = this.state.recipe;
    const { plan } = await client.planTestData(
      { ...place, recipe: { seed, today }, refresh: true },
      { signal: stop.signal },
    );
    if (this.planStop !== stop) {
      return;
    }
    const tables = plan?.tables ?? [];
    const names = tables.flatMap((t) => (t.refusal === "" ? [t.name] : []));
    const { alone } = this;
    const first = Object.keys(this.state.recipe.tables).length === 0;
    let recipe = this.state.recipe;
    if (alone !== undefined) {
      recipe = withChecked(
        withChecked(recipe, Object.keys(recipe.tables), false),
        names.filter((name) => name === alone),
        true,
      );
    } else if (first) {
      recipe = withChecked(recipe, names, true);
    }
    this.choose(fitted(recipe, tables));
    const before = this.state.plan;
    this.set({
      changed: (before && changedSince(before.tables, tables)) ?? this.state.changed,
      ...(before ? {} : { plan }),
      ...(alone === undefined
        ? {}
        : {
            needle: "",
            found: [],
            look: false,
            folds: [...new Set([...this.state.folds, alone])],
            goTo: alone,
          }),
    });
    this.alone = undefined;
    this.stale = false;
    this.readAt = Date.now();
  }

  /** question asks the last question, over counts read as it opens. */
  question(): void {
    this.set({ asking: true });
    this.reload();
  }

  /** fill adds the plan's rows. typedName is the name the customer typed, where one was asked for. */
  fill(typedName: string): void {
    const { place } = this;
    if (!place || this.runStop) {
      return;
    }
    const { recipe } = this.state;
    const stop = new AbortController();
    this.runStop = stop;
    window.addEventListener("beforeunload", this.askFirst);
    this.set({
      asking: false,
      view: "fill",
      counted: undefined,
      countError: undefined,
      run: { ...idleRun, phase: "running", seed: recipe.seed, startTime: Date.now() },
    });
    follow(
      client.fillTestData(
        { ...place, recipe: sent(recipe), writesConfirmed: true, typedName },
        { signal: stop.signal },
      ),
      (events) => {
        if (this.runStop === stop) {
          this.set({ run: told(this.state.run, events, Date.now()) });
        }
      },
      (error) => {
        window.removeEventListener("beforeunload", this.askFirst);
        if (this.runStop !== stop) {
          return;
        }
        this.runStop = undefined;
        const { run } = this.state;
        this.set({
          run: {
            ...run,
            phase: "done",
            endTime: Date.now(),
            error: run.done ? undefined : (error ?? new Error("The fill's stream closed.")),
          },
        });
        const outcome = outcomeOf(this.state.run);
        if (outcome === "filled" || outcome === "lost") {
          void invalidateCatalog(place.connectionId);
          this.stale = true;
        }
        if (outcome === "filled") {
          void this.ask();
        }
      },
    );
  }

  /** cancel asks the server to stop, and goes on reading the stream to its end, which says that nothing was kept. */
  cancel(): void {
    const { run } = this.state;
    if (run.phase !== "running") {
      return;
    }
    this.set({ run: { ...run, phase: "cancelling" } });
    if (run.id === "") {
      this.runStop?.abort();
      return;
    }
    client.cancelTestDataFill({ fillId: run.id }).catch(() => this.runStop?.abort());
  }

  /** count reads how many rows each table holds now, after a connection was lost. */
  async count(): Promise<void> {
    const { place } = this;
    const { recipe, run } = this.state;
    if (!place) {
      return;
    }
    this.set({ counting: true, countError: undefined });
    try {
      const { plan } = await client.planTestData({
        ...place,
        // A table left out of a recipe is not counted: it has the planner's estimate.
        recipe: {
          seed: recipe.seed,
          today: recipe.today,
          tables: run.tables.map((t) => ({ table: t.table, count: { case: "rows", value: 0n } })),
        },
        refresh: true,
      });
      this.set({
        counted: Object.fromEntries((plan?.tables ?? []).map((t) => [t.name, t])),
      });
    } catch (error) {
      this.set({ countError: error });
    } finally {
      this.set({ counting: false });
    }
  }

  /** save writes the plan's rows as SQL to a file, and none to the database. closed is told how it ended. */
  save(path: string, overwrite: boolean, closed: (written: Written | undefined) => void): void {
    const { place } = this;
    if (!place || this.saveStop) {
      return;
    }
    const stop = new AbortController();
    this.saveStop = stop;
    this.set({ saving: { path, table: 0, rows: 0 } });
    let written: Written | undefined;
    follow(
      client.writeTestData(
        { ...place, recipe: sent(this.state.recipe), path, overwrite },
        { signal: stop.signal },
      ),
      (events) => {
        for (const { event } of events) {
          if (event.case === "progress") {
            this.set({
              saving: { path, table: event.value.table, rows: Number(event.value.rows) },
            });
          } else if (event.case === "done") {
            written = { path: event.value.path, rows: Number(event.value.rows) };
          }
        }
      },
      (error) => {
        if (this.saveStop !== stop) {
          return;
        }
        this.saveStop = undefined;
        this.set({ saving: undefined });
        closed(
          written ??
            (stop.signal.aborted
              ? undefined
              : { error: error ?? new Error("The file was not finished.") }),
        );
      },
    );
  }

  stopSaving(): void {
    this.saveStop?.abort();
  }

  /** busy reports a fill or a file under way. */
  get busy(): boolean {
    return this.runStop !== undefined || this.saveStop !== undefined;
  }

  get fills(): boolean {
    return this.runStop !== undefined;
  }

  /** release stops what runs. Closing a fill's stream stops it as a cancel does. */
  release(): void {
    clearTimeout(this.timer);
    for (const stop of [this.planStop, this.runStop, this.saveStop]) {
      stop?.abort();
    }
    this.planStop = this.runStop = this.saveStop = undefined;
    window.removeEventListener("beforeunload", this.askFirst);
  }
}

/** open are the plans in memory, by their connection and then by their tab. */
const open = new Map<string, Map<string, TestData>>();

/** testData is a tab's plan, made when it is first asked for. */
export function testData(connectionId: string, tabId: string): TestData {
  const tabs = open.get(connectionId) ?? new Map<string, TestData>();
  open.set(connectionId, tabs);
  const found = tabs.get(tabId) ?? new TestData();
  tabs.set(tabId, found);
  return found;
}

/** forgetTestData lets go of a closed tab's plan, or of a closed connection's, stopping what they run. */
export function forgetTestData(connectionId: string, tabId?: string): void {
  const tabs = open.get(connectionId);
  for (const [id, store] of tabs ?? []) {
    if (tabId === undefined || id === tabId) {
      store.release();
      tabs?.delete(id);
    }
  }
}

/** fillingIn reports a fill under way in a tab of a connection, or in any of its tabs. */
export function fillingIn(connectionId: string, tabId?: string): boolean {
  return [...(open.get(connectionId) ?? [])].some(
    ([id, store]) => store.fills && (tabId === undefined || id === tabId),
  );
}

export function useTestData(store: TestData): TestDataState {
  return useSyncExternalStore(store.subscribe, store.snapshot, store.snapshot);
}
