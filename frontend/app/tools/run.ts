import { useCallback, useEffect, useLayoutEffect, useReducer, useRef } from "react";

import type { ToolRunEvent } from "~/gen/dbselect/v1/database_tools_pb";
import { client } from "~/lib/api";
import { idle, reduce, type Run } from "./model";

/** FLUSH is how often a run's events are drawn, in milliseconds: a tool may write hundreds of lines a second. */
const FLUSH = 80;

/** Stream is a dump's or a restore's answer: its events as they come. */
type Stream = AsyncIterable<{ event?: ToolRunEvent }>;

interface Live {
  runId: string;
  stop: AbortController;
  cancelled: boolean;
}

/** ToolRun is a dialog's run of its tool: what its events have told, and the ways to start, stop, and forget it. */
export interface ToolRun {
  run: Run;
  start: (open: (runId: string, signal: AbortSignal) => Stream) => void;
  cancel: () => void;
  reset: () => void;
}

/**
 * useToolRun runs one dump or restore at a time on a connection and keeps what its events tell. Cancel asks the
 * server to stop the tool, then gives up on the stream; a caller that goes away while its tool runs cancels it.
 * Each round, an opening of the dialog, starts afresh.
 */
export function useToolRun(connectionId: string, round: number): ToolRun {
  const [run, dispatch] = useReducer(reduce, idle);
  const live = useRef<Live | null>(null);

  const start = useCallback((open: (runId: string, signal: AbortSignal) => Stream) => {
    if (live.current) {
      return;
    }
    const mine: Live = {
      runId: crypto.randomUUID(),
      stop: new AbortController(),
      cancelled: false,
    };
    live.current = mine;
    dispatch({ type: "start", time: Date.now() });
    let waiting: ToolRunEvent[] = [];
    const flush = () => {
      if (waiting.length > 0) {
        dispatch({ type: "events", events: waiting });
        waiting = [];
      }
    };
    const timer = setInterval(flush, FLUSH);
    const closed = (error?: unknown) => {
      clearInterval(timer);
      flush();
      live.current = null;
      dispatch({ type: "closed", time: Date.now(), cancelled: mine.cancelled, error });
    };
    void (async () => {
      try {
        for await (const { event } of open(mine.runId, mine.stop.signal)) {
          if (event) {
            waiting.push(event);
          }
        }
        closed();
      } catch (error) {
        closed(error);
      }
    })();
  }, []);

  const cancel = useCallback(() => {
    const mine = live.current;
    if (!mine || mine.cancelled) {
      return;
    }
    mine.cancelled = true;
    dispatch({ type: "cancelling" });
    // The tool is stopped by the server, which then ends the stream; the stream is given up on either way.
    void client
      .cancelToolRun({ connectionId, runId: mine.runId })
      .catch(() => undefined)
      .then(() => mine.stop.abort());
  }, [connectionId]);

  useEffect(() => cancel, [cancel]);

  const reset = useCallback(() => dispatch({ type: "reset" }), []);
  // Before the paint, so an opening never shows the run before it.
  useLayoutEffect(reset, [round, reset]);

  return { run, start, cancel, reset };
}
