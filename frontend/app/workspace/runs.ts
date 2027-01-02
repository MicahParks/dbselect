import { useSyncExternalStore } from "react";

import {
  type ExecuteQueryResponse,
  ExplainMode,
  type RunRoutineResponse,
  type WritesNeedConfirming,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import type { LargeReads, SourceRead } from "~/gen/dbselect/v1/across_pb";
import type { Plan, QueryError, ResultColumn } from "~/gen/dbselect/v1/result_pb";
import type { ArgumentValue, RoutineOutput } from "~/gen/dbselect/v1/routine_pb";
import type { RunTarget } from "~/editor/sql-editor";
import {
  client,
  connectionsNeeded,
  errorMessage,
  largeReadsOf,
  parametersNeeded,
  writesToConfirm,
} from "~/lib/api";
import { utf16Index } from "~/lib/text";
import { ResultRows } from "~/grid/result-rows";
import { refreshTransactions, setTransaction } from "./consoles";
import { requested, type Parameters } from "./parameters";
import { keepPlan } from "./plans";
import { ofConnection, tabPlace, type TabPlace } from "./tab-place";

/** ResultRun is one of a statement's result sets: a SQL Server batch, a procedure, or a CALL returns several. */
export interface ResultRun {
  /** result numbers the statement's result sets from 0. */
  result: number;
  columns: ResultColumn[];
  /** rows are the rows kept, one store for the life of the result, which each batch is appended to. */
  rows: ResultRows;
  /** kept is how many rows the store held when this state of the result was made. */
  kept: number;
  /** rowCount is every row the result set produced, the ones not kept included, once it is done. */
  rowCount: bigint;
  truncated: boolean;
  /** capped is a result set read only to the rows kept: rowCount is those, and more rows were not counted. */
  capped: boolean;
  done: boolean;
}

export interface StatementRun {
  index: number;
  offset: number;
  length: number;
  status: "running" | "done" | "failed";
  results: ResultRun[];
  commandTag?: string;
  rowsAffected: bigint;
  durationMs: bigint;
  error?: QueryError;
  /** scripted is one that runs in its script alone: a command, or a statement that takes a variable the script sets. */
  scripted: boolean;
  /** refused is the one a run was refused for before it began: nothing ran. */
  refused?: boolean;
  /** unheard is one the database gave no answer to, whose changes it may have kept. */
  unheard?: boolean;
  /** plan is the statement's plan when it ran under EXPLAIN, in place of rows. */
  plan?: Plan;
  /** parameters are the names of the values it was bound, of its run's. */
  parameters: string[];
  /**
   * reads are what a statement of a query across connections asks of each connection's table, and how far each has
   * come; notices are sentences on its comparisons.
   */
  reads?: SourceRead[];
  notices?: string[];
}

/** Said is a command of the database's own client that asked nothing of the database, and what the run says of it. */
interface Said {
  offset: number;
  length: number;
  text: string;
  /** passed is one that did nothing here. */
  passed: boolean;
}

/** RunOptions are how a run reads and what the customer has agreed to: RunStore.start. */
export interface RunOptions {
  countAll?: boolean;
  writesConfirmed?: boolean;
  /** parameters are the values for the text's :name parameters; asWritten sends the text as it stands. */
  parameters?: Parameters;
  asWritten?: boolean;
  /** largeReads says the customer agreed to a query across connections holding a large table whole. */
  largeReads?: boolean;
}

export interface QueryRun {
  place: TabPlace;
  queryId: string;
  sql: string;
  /** offset is where sql starts within the editor document, in UTF-16 units. */
  offset: number;
  /** cursor ran only the statement at this code point offset of sql. */
  cursor?: number;
  /** countAll read every result to its end to count its rows. */
  countAll: boolean;
  explain: ExplainMode;
  /** parameters are the values the run was sent, and asWritten that its text was sent as it stood. */
  parameters: Parameters;
  asWritten: boolean;
  status: "running" | "done" | "cancelled" | "failed";
  statements: StatementRun[];
  /** said are the script's commands that ran beside its statements, in their order. */
  said: Said[];
  statementCount?: number;
  durationMs?: bigint;
  startedAt: number;
  /** error is a transport failure; SQL failures live on the statement. */
  error?: string;
  /**
   * asks are the statements of a run that was refused until they are confirmed: writes, or a write with no WHERE.
   * Nothing ran, and the tab still shows the run before it.
   */
  asks?: WritesNeedConfirming;
  /** needs are the names of the parameters a run was refused for: nothing ran, as above. */
  needs?: { missing: string[]; unreadable: string[] };
  /** large is the table a query across connections would read whole, which it asks about first: nothing ran. */
  large?: LargeReads;
  /** closed are the saved connections it names that are not open: nothing ran. */
  closed?: string[];
  /** messages are the lines a routine printed, and outputs the values it handed back. */
  messages?: string[];
  outputs?: RoutineOutput[];
}

/** RoutineCall is a call of a routine: sql is how the tab writes it, and values are what is sent. */
interface RoutineCall {
  schema: string;
  id: string;
  values: ArgumentValue[];
  sql: string;
}

const noParameters: Parameters = new Map();

/** RunStore keeps the latest run of each tab on each connection in memory, until the connection closes. */
class RunStore {
  private runs = new Map<TabPlace, QueryRun>();
  private listeners = new Map<TabPlace, Set<() => void>>();
  private pending = new Set<TabPlace>();

  get(place: TabPlace): QueryRun | undefined {
    return this.runs.get(place);
  }

  subscribe(place: TabPlace, listener: () => void): () => void {
    let set = this.listeners.get(place);
    if (!set) {
      set = new Set();
      this.listeners.set(place, set);
    }
    set.add(listener);
    return () => {
      set.delete(listener);
    };
  }

  private set(run: QueryRun, immediate = false): void {
    this.runs.set(run.place, run);
    if (immediate) {
      this.pending.delete(run.place);
      this.notify(run.place);
      return;
    }
    // Row batches arrive quickly; coalesce renders to one per frame.
    if (!this.pending.has(run.place)) {
      this.pending.add(run.place);
      requestAnimationFrame(() => {
        this.pending.delete(run.place);
        this.notify(run.place);
      });
    }
  }

  private notify(place: TabPlace): void {
    for (const listener of this.listeners.get(place) ?? []) {
      listener();
    }
  }

  /** forget drops a closed connection's runs, and what one still going says. */
  forget(connectionId: string): void {
    for (const place of ofConnection(this.runs.keys(), connectionId)) {
      this.runs.delete(place);
      this.notify(place);
    }
  }

  /**
   * start runs a target on the tab's console in place of the tab's last run. countAll reads every result to its
   * end: without it a statement that only reads stops at the rows kept, and its count there. writesConfirmed says
   * the customer agreed to what the run was refused over.
   */
  async start(
    tabId: string,
    connectionId: string,
    { text: sql, offset, cursor }: RunTarget,
    explain = ExplainMode.UNSPECIFIED,
    {
      countAll = false,
      writesConfirmed = false,
      parameters = noParameters,
      asWritten = false,
      largeReads = false,
    }: RunOptions = {},
  ): Promise<QueryRun> {
    const run = {
      ...started(tabPlace(connectionId, tabId), sql),
      offset,
      cursor,
      countAll,
      explain,
      parameters,
      asWritten,
    };
    // The tab's id names its console, which holds what one run leaves open for the next.
    const request = {
      connectionId,
      consoleId: tabId,
      queryId: run.queryId,
      sql,
      explain,
      cursor,
      countAll,
      writesConfirmed,
      parameters: asWritten ? [] : requested(parameters),
      asWritten,
      largeReads,
    };
    return this.follow(connectionId, tabId, run, () => client.executeQuery(request));
  }

  /** startRoutine calls a routine in place of the tab's last run. Its result sets are those of one statement. */
  async startRoutine(
    tabId: string,
    connectionId: string,
    { sql, ...call }: RoutineCall,
    writesConfirmed: boolean,
  ): Promise<QueryRun> {
    return this.followRoutine(tabId, connectionId, sql, (queryId) =>
      client.runRoutine({ connectionId, queryId, writesConfirmed, ...call }),
    );
  }

  /**
   * followRoutine keeps a call of a routine as the tab's run, from events that say what it prints, returns, and
   * reads: a run's own, or a debugger's, which steps through the same call.
   */
  async followRoutine(
    tabId: string,
    connectionId: string,
    sql: string,
    events: (queryId: string) => AsyncIterable<Pick<RunRoutineResponse, "event">>,
  ): Promise<QueryRun> {
    const run: QueryRun = {
      ...started(tabPlace(connectionId, tabId), sql),
      messages: [],
      outputs: [],
    };
    return this.follow(connectionId, tabId, run, async function* (update) {
      let messages: string[] = [];
      for await (const { event } of events(run.queryId)) {
        if (event.case === "message") {
          messages = [...messages, event.value];
          update({ messages });
        } else if (event.case === "outputs") {
          update({ outputs: event.value.outputs });
        } else if (event.case === "run") {
          yield event.value;
        }
      }
    });
  }

  /** follow keeps run as the tab's, as the events of it say. */
  private async follow(
    connectionId: string,
    tabId: string,
    begun: QueryRun,
    events: (update: (patch: Partial<QueryRun>) => void) => AsyncIterable<ExecuteQueryResponse>,
  ): Promise<QueryRun> {
    const { place, queryId } = begun;
    const before = this.runs.get(place);
    let run = begun;
    this.set(run, true);
    const shown = () => this.runs.get(place)?.queryId === queryId;
    const update = (patch: Partial<QueryRun>, immediate = false) => {
      run = { ...run, ...patch };
      // A connection closed, or a tab run again, has no use for what this run still says.
      if (shown()) {
        this.set(run, immediate);
      }
    };
    const patchStatement = (index: number, patch: Partial<StatementRun>, immediate = false) => {
      const statements = run.statements.map((s) => (s.index === index ? { ...s, ...patch } : s));
      update({ statements }, immediate);
    };
    const patchResult = (
      index: number,
      result: number,
      patch: (r: ResultRun) => Partial<ResultRun>,
      immediate = false,
    ) => {
      const statement = run.statements.find((s) => s.index === index);
      if (statement) {
        const results = statement.results.map((r) =>
          r.result === result ? { ...r, ...patch(r) } : r,
        );
        patchStatement(index, { results }, immediate);
      }
    };
    try {
      for await (const event of events(update)) {
        switch (event.event.case) {
          case "started": {
            const s = event.event.value;
            update(
              {
                statements: [
                  ...run.statements,
                  {
                    index: s.index,
                    offset: s.offset,
                    length: s.length,
                    status: "running",
                    scripted: s.scripted,
                    results: [],
                    rowsAffected: 0n,
                    durationMs: 0n,
                    parameters: [],
                  },
                ],
              },
              true,
            );
            break;
          }
          case "columns": {
            const c = event.event.value;
            const current = run.statements.find((s) => s.index === c.index);
            if (current) {
              const result: ResultRun = {
                result: c.result,
                columns: c.columns,
                rows: new ResultRows(c.columns.length),
                kept: 0,
                rowCount: 0n,
                truncated: false,
                capped: false,
                done: false,
              };
              patchStatement(c.index, { results: [...current.results, result] }, true);
            }
            break;
          }
          case "rows": {
            const batch = event.event.value;
            patchResult(batch.index, batch.result, (r) => {
              r.rows.append(batch.rows);
              return { kept: r.rows.length };
            });
            break;
          }
          case "resultDone": {
            const d = event.event.value;
            patchResult(
              d.index,
              d.result,
              () => ({
                rowCount: d.rowCount,
                truncated: d.truncated,
                capped: d.rowCountCapped,
                done: true,
              }),
              true,
            );
            break;
          }
          case "done": {
            const d = event.event.value;
            const last = run.statements.find((s) => s.index === d.index)?.results.at(-1);
            if (last) {
              patchResult(d.index, last.result, () => ({
                rowCount: d.rowCount,
                truncated: d.truncated,
                capped: d.rowCountCapped,
                done: true,
              }));
            }
            patchStatement(
              d.index,
              {
                status: "done",
                commandTag: d.commandTag,
                rowsAffected: d.rowsAffected,
                durationMs: d.durationMillis,
                plan: d.plan,
                parameters: d.parameters,
              },
              true,
            );
            const planned = run.statements.find((s) => s.index === d.index);
            if (d.plan && planned) {
              keepPlan(place, {
                id: `${queryId}:${d.index}`,
                plan: d.plan,
                sql: statementSql(run, planned),
                at: Date.now(),
              });
            }
            break;
          }
          case "failed":
            patchStatement(
              event.event.value.index,
              {
                status: "failed",
                error: event.event.value.error,
                refused: event.event.value.refused,
                unheard: event.event.value.unheard,
              },
              true,
            );
            break;
          case "said":
            update({ said: [...run.said, event.event.value] });
            break;
          case "reads": {
            const { index, reads, notices } = event.event.value;
            patchStatement(index, { reads, notices });
            break;
          }
          case "finished": {
            const f = event.event.value;
            setTransaction(connectionId, tabId, f.transaction);
            update(
              {
                status: f.cancelled
                  ? "cancelled"
                  : run.statements.some((s) => s.status === "failed")
                    ? "failed"
                    : "done",
                durationMs: f.durationMillis,
                statementCount: f.statementCount,
              },
              true,
            );
            break;
          }
        }
      }
      if (run.status === "running") {
        update({ status: "done", durationMs: BigInt(Date.now() - run.startedAt) }, true);
      }
    } catch (err) {
      const refused = {
        asks: writesToConfirm(err),
        needs: parametersNeeded(err),
        large: largeReadsOf(err),
        closed: connectionsNeeded(err),
      };
      if (refused.asks || refused.needs || refused.large || refused.closed) {
        if (!shown()) {
          return { ...run, status: "cancelled", ...refused };
        }
        if (before) {
          this.set(before, true);
        } else {
          this.runs.delete(place);
          this.notify(place);
        }
        return { ...run, status: "cancelled", ...refused };
      }
      refreshTransactions(connectionId);
      update(
        {
          status: "failed",
          error: errorMessage(err),
          durationMs: BigInt(Date.now() - run.startedAt),
        },
        true,
      );
    }
    return run;
  }

  async cancel(tabId: string, connectionId: string): Promise<void> {
    const run = this.runs.get(tabPlace(connectionId, tabId));
    if (!run || run.status !== "running") {
      return;
    }
    try {
      await client.cancelQuery({ connectionId, queryId: run.queryId });
    } catch {
      // The query may have finished in the meantime.
    }
  }
}

function started(place: TabPlace, sql: string): QueryRun {
  return {
    place,
    queryId: crypto.randomUUID(),
    sql,
    offset: 0,
    countAll: false,
    explain: ExplainMode.UNSPECIFIED,
    parameters: noParameters,
    asWritten: false,
    status: "running",
    statements: [],
    said: [],
    startedAt: Date.now(),
  };
}

export const runs = new RunStore();

export function useRun(place: TabPlace): QueryRun | undefined {
  return useSyncExternalStore(
    (listener) => runs.subscribe(place, listener),
    () => runs.get(place),
    () => undefined,
  );
}

/** statementSql is a statement's or a command's own text, of all its run was sent. */
export function statementSql(
  run: Pick<QueryRun, "sql">,
  statement: Pick<StatementRun, "offset" | "length">,
): string {
  return run.sql.slice(
    utf16Index(run.sql, statement.offset),
    utf16Index(run.sql, statement.offset + statement.length),
  );
}

/** ranSql is the text a run executed: the statement at its cursor, or all it was sent. */
export function ranSql(run: QueryRun): string {
  const first = run.statements[0] ?? run.said[0];
  return run.cursor === undefined || !first ? run.sql : statementSql(run, first);
}
