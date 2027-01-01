import type { MessageInitShape } from "@bufbuild/protobuf";
import { useSyncExternalStore } from "react";

import type { DataCascade } from "~/gen/dbselect/v1/data_compare_pb";
import type {
  SyncDataResponse,
  WriteDataReportResponse,
  WriteDataSyncResponse,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import type { SchemaRefSchema } from "~/gen/dbselect/v1/schema_compare_pb";
import { client, queryClient } from "~/lib/api";
import { listenerSet } from "~/lib/listeners";
import { follow, running } from "~/tools/lifecycle";
import type { Included, Narrowing, Spec } from "./data-plan";
import { begun, cascadesOf, idleRun, idleSync, notHeld, reduceRun, reduceSync } from "./data-run";
import type { Run, SyncRun } from "./data-run";
import { kindOf, selectionsOf, withheld, type Listed, type Selection } from "./data-selection";

type SchemaRef = MessageInitShape<typeof SchemaRefSchema>;

/** Sides are the two schemas a compare reads. */
export interface Sides {
  source: SchemaRef;
  target: SchemaRef;
}

/** Asked is a sync refused until the rows it would reach in other tables are agreed to. */
interface Asked {
  cascades: DataCascade[];
  moveSequences: boolean;
}

/**
 * DataState is one data compare as the customer left it: what to compare, the compare itself, what is checked
 * of it, and the sync. It is held in memory alone, since all of it is the customer's data or says what it is, but for
 * the names the narrowing is made of, which a reload of the page keeps.
 */
export interface DataState {
  narrowing: Narrowing;
  included: Included;
  /** editing shows the tables to compare though a compare is held. */
  editing: boolean;
  /** folds are the pairs whose narrowing is open, by id. */
  folds: readonly string[];
  needle: string;
  run: Run;
  selection: Selection;
  /** rows are the tables whose rows are open, by place, each on the kind shown. */
  rows: Readonly<Record<number, Listed>>;
  /** sameOpen lists the tables that are the same, which are counted otherwise. */
  sameOpen: boolean;
  /** moveSequences is the customer's answer to the offer; it is sent only where the offer is made. */
  moveSequences: boolean;
  sync: SyncRun;
  asked?: Asked;
  /** lost is a compare the server no longer holds: its counts stand, and none of its rows is read or written. */
  lost: boolean;
}

const initial: DataState = {
  narrowing: {},
  included: {},
  editing: false,
  folds: [],
  needle: "",
  run: idleRun,
  selection: {},
  rows: {},
  sameOpen: false,
  moveSequences: true,
  sync: idleSync,
  lost: false,
};

/** fresh is what a new compare starts from: nothing checked, no rows open, no sync, every table shown. */
const fresh: Partial<DataState> = {
  needle: "",
  selection: {},
  rows: {},
  editing: false,
  sync: idleSync,
  asked: undefined,
  lost: false,
};

/** rowsKey is the query key of a compare's listed rows: all of them, a table's, or one kind's. */
export function rowsKey(compareId: string, table?: number, kind?: Listed): unknown[] {
  return ["data-rows", compareId, table, kind].filter((part) => part !== undefined);
}

const keyOf = (place: string) => `dbselect:data-compare:${place}`;

/**
 * keepNarrowing keeps how a compare's tables are paired over a reload, but no condition, since one holds values, and
 * not that a file wins over later changes, which is chosen for the changes there are.
 */
function keepNarrowing(place: string, narrowing: Narrowing): void {
  try {
    const names = Object.fromEntries(
      Object.entries(narrowing).map(([target, n]) => [
        target,
        { ...n, sourceWhere: "", targetWhere: "", overwrite: false },
      ]),
    );
    if (Object.keys(names).length === 0) {
      sessionStorage.removeItem(keyOf(place));
    } else {
      sessionStorage.setItem(keyOf(place), JSON.stringify(names));
    }
  } catch {
    // Storage may be off or full: the pairs are then picked again.
  }
}

function keptNarrowing(place: string): Narrowing {
  try {
    return JSON.parse(sessionStorage.getItem(keyOf(place)) ?? "{}") as Narrowing;
  } catch {
    return {};
  }
}

/**
 * DataCompare is one data compare and what runs for it. It lives outside the screen that draws it, so a compare
 * or a sync under way goes on while another tab is shown, and coming back finds everything as it was left.
 */
export class DataCompare {
  private state: DataState;
  private listeners = listenerSet();
  private sides: Sides | undefined;
  private reading: AbortController | undefined;
  private writing: AbortController | undefined;
  // A sync that the page's closing would stop asks first, as pending changes do.
  private askFirst = (event: BeforeUnloadEvent) => event.preventDefault();

  constructor(private readonly place: string) {
    const narrowing = keptNarrowing(place);
    this.state = { ...initial, narrowing, folds: Object.keys(narrowing) };
  }

  subscribe = this.listeners.subscribe;

  snapshot = (): DataState => this.state;

  set(change: Partial<DataState>): void {
    this.state = { ...this.state, ...change };
    if (change.narrowing) {
      keepNarrowing(this.place, change.narrowing);
    }
    this.listeners.notify();
  }

  /** check sets what is checked. A box turned after a refusal answers it. */
  check(selection: Selection): void {
    this.set({ selection, sync: running(this.state.sync) ? this.state.sync : idleSync });
  }

  /** compare starts a compare of the pairs asked for, and lets go of the one held. */
  compare(sides: Sides, specs: readonly Spec[]): void {
    this.release();
    const stop = new AbortController();
    this.reading = stop;
    this.sides = sides;
    this.set({ ...fresh, run: begun(specs, Date.now()) });
    const mine = () => this.reading === stop;
    follow(
      client.compareData({ ...sides, specs: [...specs] }, { signal: stop.signal }),
      (events) => {
        if (mine()) {
          const run = reduceRun(this.state.run, { type: "events", events });
          this.set({ run, selection: withheld(this.state.selection, run) });
        }
      },
      (error) => {
        if (!mine()) {
          return;
        }
        this.reading = undefined;
        const closed = { time: Date.now(), cancelled: stop.signal.aborted, error };
        this.set({ run: reduceRun(this.state.run, { type: "closed", ...closed }) });
      },
    );
  }

  /** again compares the same pairs once more. */
  again(): void {
    if (this.sides) {
      this.compare(this.sides, this.state.run.specs);
    }
  }

  /** cancel stops a compare by closing its stream, which is how the server is told. */
  cancel(): void {
    this.set({ run: reduceRun(this.state.run, { type: "cancelling" }) });
    this.reading?.abort();
  }

  // A compare the server answers it does not hold is said so once, for every way its rows are reached.
  private lose = (error: unknown): never => {
    if (notHeld(error)) {
      this.set({ lost: true, sync: idleSync, asked: undefined });
    }
    throw error;
  };

  private async *held<T>(stream: AsyncIterable<T>): AsyncIterable<T> {
    try {
      yield* stream;
    } catch (error) {
      this.lose(error);
    }
  }

  /** page reads the rows of one kind that a table differs in, a page of them. */
  page(table: number, kind: Listed, pageSize: number, pageToken = "", signal?: AbortSignal) {
    const { compareId } = this.state.run;
    return client
      .listDataDifferences(
        { compareId, table, kind: kindOf(kind), pageSize, pageToken },
        { signal },
      )
      .catch(this.lose);
  }

  /** write is the checked rows written as SQL: to the file at path, or as text where path is empty. */
  write(
    path: string,
    overwrite: boolean,
    signal?: AbortSignal,
  ): AsyncIterable<WriteDataSyncResponse> {
    const { run, selection, moveSequences } = this.state;
    const tables = selectionsOf(selection, run);
    return this.held(
      client.writeDataSync(
        { compareId: run.compareId, tables, path, overwrite, moveSequences },
        { signal },
      ),
    );
  }

  /** report is every difference of the pair at a place, read again and written to the file at path. */
  report(
    table: number,
    path: string,
    overwrite: boolean,
    signal?: AbortSignal,
  ): AsyncIterable<WriteDataReportResponse> {
    const { compareId } = this.state.run;
    return this.held(client.writeDataReport({ compareId, table, path, overwrite }, { signal }));
  }

  /** script is the checked rows as SQL text, which the server refuses where it is too long for an editor. */
  async script(signal?: AbortSignal): Promise<string> {
    let text = "";
    for await (const { event } of this.write("", false, signal)) {
      if (event.case === "done") {
        text = event.value.text;
      }
    }
    return text;
  }

  private written(
    signal: AbortSignal,
    moveSequences: boolean,
    agreedCascades: DataCascade[],
  ): AsyncIterable<SyncDataResponse> {
    const { run, selection } = this.state;
    const tables = selectionsOf(selection, run);
    return this.held(
      client.syncData(
        { compareId: run.compareId, tables, moveSequences, agreedCascades },
        { signal },
      ),
    );
  }

  /** sync writes the checked rows to the target. A refusal over rows of other tables becomes a question. */
  sync(moveSequences: boolean, agreed: DataCascade[] = []): void {
    if (this.writing) {
      return;
    }
    const stop = new AbortController();
    this.writing = stop;
    window.addEventListener("beforeunload", this.askFirst);
    this.set({ sync: reduceSync(idleSync, { type: "start", time: Date.now() }), asked: undefined });
    follow(
      this.written(stop.signal, moveSequences, agreed),
      (events) => {
        if (this.writing === stop) {
          this.set({ sync: reduceSync(this.state.sync, { type: "events", events }) });
        }
      },
      (error) => {
        window.removeEventListener("beforeunload", this.askFirst);
        if (this.writing !== stop) {
          return;
        }
        this.writing = undefined;
        if (this.state.lost) {
          return;
        }
        const cascades = stop.signal.aborted ? undefined : cascadesOf(error);
        if (cascades) {
          this.set({ sync: idleSync, asked: { cascades, moveSequences } });
          return;
        }
        const closed = { time: Date.now(), cancelled: stop.signal.aborted, error };
        const sync = reduceSync(this.state.sync, { type: "closed", ...closed });
        this.set({ sync });
        if (sync.phase === "done") {
          this.letGo();
        }
      },
    );
  }

  /** agree sends the sync again with the rows it was refused over agreed to, exactly as they were listed. */
  agree(): void {
    const { asked } = this.state;
    if (asked) {
      this.sync(asked.moveSequences, asked.cascades);
    }
  }

  /** decline goes back from the question of other tables' rows: nothing was written. */
  decline(): void {
    this.set({ asked: undefined });
  }

  /** stopSync closes a sync's stream: the server rolls back unless it has committed. */
  stopSync(): void {
    this.set({ sync: reduceSync(this.state.sync, { type: "cancelling" }) });
    this.writing?.abort();
  }

  /** syncing reports a sync under way. */
  get syncing(): boolean {
    return this.writing !== undefined;
  }

  /** reads reports whether a connection is one of the compare's two. */
  reads(connectionId: string): boolean {
    return [this.sides?.source.connectionId, this.sides?.target.connectionId].includes(
      connectionId,
    );
  }

  /** letGo tells the server the compare is no longer wanted, and forgets its listed rows. */
  private letGo(): void {
    const { compareId } = this.state.run;
    if (compareId !== "") {
      queryClient.removeQueries({ queryKey: rowsKey(compareId) });
      void client.deleteDataCompare({ compareId }).catch(() => undefined);
    }
  }

  /** clear lets go of the compare held and goes back to the tables to compare. */
  clear(): void {
    this.release();
    this.set({ ...fresh, run: idleRun });
  }

  /** release stops what runs and lets go of the compare held. */
  release(): void {
    this.reading?.abort();
    this.reading = undefined;
    this.writing?.abort();
    this.writing = undefined;
    this.letGo();
  }
}

const stores = new Map<string, DataCompare>();

/** placeOf names a compare's data in memory: its target's workspace, its tab, and its one table where it has one. */
export function placeOf(connectionId: string, tabId: string, table = ""): string {
  return [connectionId, tabId, table].join("\n");
}

/** dataCompare is a place's compare, made when it is first asked for. */
export function dataCompare(place: string): DataCompare {
  let found = stores.get(place);
  if (!found) {
    found = new DataCompare(place);
    stores.set(place, found);
  }
  return found;
}

function forget(gone: (place: string, store: DataCompare) => boolean): void {
  for (const [place, store] of stores) {
    if (gone(place, store)) {
      store.release();
      stores.delete(place);
      keepNarrowing(place, {});
    }
  }
}

/** forgetTab lets go of a closed compare tab's data, every table's it was narrowed to. */
export function forgetTab(connectionId: string, tabId: string): void {
  const prefix = placeOf(connectionId, tabId);
  forget((place) => place.startsWith(prefix));
}

/** forgetConnection lets go of the compares that read a closed connection: the server has dropped them. */
export function forgetConnection(connectionId: string): void {
  forget((place, store) => place.startsWith(`${connectionId}\n`) || store.reads(connectionId));
}

/**
 * syncingIn reports a sync under way in one compare tab of a workspace, or with no tab named one that reads or
 * writes the connection, whichever workspace its tab is in.
 */
export function syncingIn(connectionId: string, tabId?: string): boolean {
  return [...stores].some(
    ([place, store]) =>
      store.syncing &&
      (tabId === undefined
        ? place.startsWith(`${connectionId}\n`) || store.reads(connectionId)
        : place.startsWith(placeOf(connectionId, tabId))),
  );
}

export function useDataState(store: DataCompare): DataState {
  return useSyncExternalStore(store.subscribe, store.snapshot, store.snapshot);
}
