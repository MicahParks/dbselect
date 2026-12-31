import { useCallback, useEffect, useLayoutEffect, useReducer, useRef } from "react";

import type { ToolRunEvent } from "~/gen/dbselect/v1/database_tools_pb";
import type {
  ExportQueryResponse,
  ExportSchemaDocumentResponse,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import { client } from "~/lib/api";
import * as documented from "./document";
import * as exported from "./export";
import { follow, type Lifecycle, type Step } from "./lifecycle";
import * as tool from "./model";

/** GRACE is how long a run the server was asked to stop has to end its own stream, in milliseconds. */
const GRACE = 5000;

interface Live {
  id: string;
  stop: AbortController;
  cancelled: boolean;
}

/** Runs is one kind of run: how its events move it on, and how the server is asked to stop one. */
interface Runs<R extends Lifecycle, E> {
  idle: R;
  reduce: (run: R, step: Step<E>) => R;
  stop: (connectionId: string, id: string) => Promise<unknown>;
}

/** RunOf is a dialog's run: what its events have told, and the ways to start, stop, and forget it. */
export interface RunOf<R extends Lifecycle, M> {
  run: R;
  /** start opens the run's stream under an id of its own, which the server stops it by. */
  start: (open: (id: string, signal: AbortSignal) => AsyncIterable<M>) => void;
  cancel: () => void;
  reset: () => void;
}

/**
 * useRun runs one thing at a time on a connection and keeps what its events tell. Cancel asks the server to stop
 * it and waits for its stream to end; a caller that goes away while it runs cancels it. Each round, an opening of
 * the dialog, starts afresh.
 */
function useRun<R extends Lifecycle, E>(
  runs: Runs<R, E>,
  connectionId: string,
  round: number,
): RunOf<R, E> {
  const [run, dispatch] = useReducer(runs.reduce, runs.idle);
  const live = useRef<Live | null>(null);

  const start = useCallback((open: (id: string, signal: AbortSignal) => AsyncIterable<E>) => {
    if (live.current) {
      return;
    }
    const mine: Live = { id: crypto.randomUUID(), stop: new AbortController(), cancelled: false };
    live.current = mine;
    dispatch({ type: "start", time: Date.now() });
    follow(
      open(mine.id, mine.stop.signal),
      (events) => dispatch({ type: "events", events }),
      (error) => {
        live.current = null;
        dispatch({ type: "closed", time: Date.now(), cancelled: mine.cancelled, error });
      },
    );
  }, []);

  const cancel = useCallback(() => {
    const mine = live.current;
    if (!mine || mine.cancelled) {
      return;
    }
    mine.cancelled = true;
    dispatch({ type: "cancelling" });
    // The server stops the run and ends the stream once nothing of the run is left, so what the dialog then says
    // was kept is true. A server that could not be asked, or a stream that outlives the grace, is given up on.
    const giveUp = () => mine.stop.abort();
    void runs.stop(connectionId, mine.id).then(() => setTimeout(giveUp, GRACE), giveUp);
  }, [runs, connectionId]);

  useEffect(() => cancel, [cancel]);

  const reset = useCallback(() => dispatch({ type: "reset" }), []);
  // Before the paint, so an opening never shows the run before it.
  useLayoutEffect(reset, [round, reset]);

  return { run, start, cancel, reset };
}

const toolRuns: Runs<tool.Run, ToolRunEvent> = {
  idle: tool.idle,
  reduce: tool.reduce,
  stop: (connectionId, runId) => client.cancelToolRun({ connectionId, runId }),
};

/** ToolRun is a dialog's run of its tool, started on a dump's or a restore's answer: its events as they come. */
export type ToolRun = RunOf<tool.Run, { event?: ToolRunEvent }>;

/** useToolRun runs one dump or restore at a time on a connection. */
export function useToolRun(connectionId: string, round: number): ToolRun {
  const { run, start, cancel, reset } = useRun(toolRuns, connectionId, round);
  const begin = useCallback<ToolRun["start"]>(
    (open) =>
      start(async function* (runId, signal) {
        for await (const { event } of open(runId, signal)) {
          if (event) {
            yield event;
          }
        }
      }),
    [start],
  );
  return { run, start: begin, cancel, reset };
}

const exportRuns: Runs<exported.Run, ExportQueryResponse> = {
  idle: exported.idle,
  reduce: exported.reduce,
  stop: (connectionId, queryId) => client.cancelQuery({ connectionId, queryId }),
};

/** ExportRun is the Export all rows dialog's run, started under the query id CancelQuery stops it by. */
export type ExportRun = RunOf<exported.Run, ExportQueryResponse>;

/** useExportRun runs one export of a statement's rows to a file at a time on a connection. */
export function useExportRun(connectionId: string, round: number): ExportRun {
  return useRun(exportRuns, connectionId, round);
}

const documentRuns: Runs<documented.Run, ExportSchemaDocumentResponse> = {
  idle: documented.idle,
  reduce: documented.reduce,
  // The server is asked nothing: it stops at the end of the stream, which giving up on it closes.
  stop: () => Promise.reject(new Error("a document stops with its stream")),
};

/** DocumentRun is the Document schema dialog's run. */
export type DocumentRun = RunOf<documented.Run, ExportSchemaDocumentResponse>;

/** useDocumentRun writes one schema document at a time on a connection. */
export function useDocumentRun(connectionId: string, round: number): DocumentRun {
  return useRun(documentRuns, connectionId, round);
}
