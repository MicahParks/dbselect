/** Phase is where a run stands: not begun, going, asked to stop, or stopped one of three ways. */
type Phase = "idle" | "running" | "cancelling" | "done" | "failed" | "cancelled";

/** Lifecycle is what every run keeps of itself, whatever it runs: a dump, a restore, an export. */
export interface Lifecycle {
  phase: Phase;
  /** error is what stopped the run where it did not get to say. */
  error?: unknown;
  /** startTime and endTime are when it began and when it stopped, in milliseconds. */
  startTime: number;
  endTime: number;
}

/** Step is what moves a run on. E is what its stream sends. */
export type Step<E> =
  | { type: "start"; time: number }
  | { type: "events"; events: readonly E[] }
  | { type: "cancelling" }
  /** closed is the stream ending: by itself, by an error, or because the customer cancelled. */
  | { type: "closed"; time: number; cancelled: boolean; error?: unknown }
  | { type: "reset" };

/** FLUSH is how often a stream's events are handed on, in milliseconds: a run may send hundreds a second. */
const FLUSH = 80;

/**
 * follow reads a stream to its end. Its events are handed on together every FLUSH milliseconds, so a fast one
 * draws no more often than that, and `closed` is told how it ended once the last of them are.
 */
export function follow<E>(
  stream: AsyncIterable<E>,
  told: (events: readonly E[]) => void,
  closed: (error?: unknown) => void,
): void {
  let waiting: E[] = [];
  const flush = () => {
    if (waiting.length > 0) {
      told(waiting);
      waiting = [];
    }
  };
  const timer = setInterval(flush, FLUSH);
  const end = (error?: unknown) => {
    clearInterval(timer);
    flush();
    closed(error);
  };
  void (async () => {
    try {
      for await (const event of stream) {
        waiting.push(event);
      }
    } catch (error) {
      end(error);
      return;
    }
    end();
  })();
}

/** Kind is one kind of run: what it is before it starts, what its events tell, and whether it ended as it should. */
interface Kind<R extends Lifecycle, E> {
  idle: R;
  told: (run: R, events: readonly E[]) => R;
  /** clean reports a run that finished, given the error its stream closed with: a cancel too late changes nothing. */
  clean: (run: R, error: unknown) => boolean;
}

/** reducer moves a kind of run on by one step. */
export function reducer<R extends Lifecycle, E>(kind: Kind<R, E>): (run: R, step: Step<E>) => R {
  return (run, step) => {
    switch (step.type) {
      case "start":
        return { ...kind.idle, phase: "running", startTime: step.time, endTime: step.time };
      case "events":
        return kind.told(run, step.events);
      case "cancelling":
        return run.phase === "running" ? { ...run, phase: "cancelling" } : run;
      case "closed": {
        const clean = kind.clean(run, step.error);
        const phase = clean ? "done" : step.cancelled ? "cancelled" : "failed";
        return { ...run, phase, error: clean ? undefined : step.error, endTime: step.time };
      }
      case "reset":
        return kind.idle;
    }
  };
}

/** running reports a run that has not stopped. */
export function running(run: Lifecycle): boolean {
  return run.phase === "running" || run.phase === "cancelling";
}
