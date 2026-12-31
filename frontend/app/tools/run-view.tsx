import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/progress-bar/progress-bar.js";
import { faBan } from "@fortawesome/sharp-solid-svg-icons/faBan";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useEffect, useRef } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Elapsed } from "~/components/feedback";
import { formatBytes, formatCount, formatDuration } from "~/lib/text";
import { running, type Lifecycle } from "./lifecycle";
import { lastWords, toolOf, type Run } from "./model";

/** saidLast is what a failed run's callout quotes of its tool: its last words, or that it had none. */
function saidLast(run: Run, tool: string): string {
  return run.ended === undefined
    ? `${tool} stopped without saying how it ended.`
    : (lastWords(run.lines) ?? `${tool} wrote nothing before it stopped.`);
}

/** Words are what a run's view says of the one kind of run it shows, a dump or a restore. */
export interface Words {
  /** doing is the run while it goes ("Dumping shop"), and counted what its bytes are ("written"). */
  doing: string;
  counted: string;
  /**
   * refused names a run the server would not start and failed one whose tool did not finish; kept says what a
   * tool that stopped early leaves behind.
   */
  refused: string;
  failed: string;
  kept: string;
}

/**
 * Going is a run while it goes: a bar, what it says of itself, and the seconds. `value` is how far along it is
 * out of a hundred, where the run knows.
 */
export function Going({
  label,
  value,
  children,
}: {
  label: string;
  value?: number;
  children: ReactNode;
}) {
  return (
    <div className="tool-progress enter">
      <wa-progress-bar
        label={label}
        indeterminate={value === undefined}
        value={value}
      ></wa-progress-bar>
      <span className="tool-progress-text" role="status">
        <span>{children}</span>
        <Elapsed />
      </span>
    </div>
  );
}

/**
 * Outcome is what became of a run once it stopped: what a clean one made, that it was cancelled, or why it
 * failed, with the way to try again. `kept` says what a run that stopped early leaves behind, where it got far
 * enough to leave anything to speak of.
 */
export function Outcome({
  run,
  done,
  kept,
  title,
  error,
  onRetry,
}: {
  run: Lifecycle;
  done: ReactNode;
  kept?: string;
  title: string;
  error: unknown;
  onRetry: () => void;
}) {
  const outcome = useRef<HTMLDivElement>(null);
  const going = running(run);
  const took = formatDuration(Math.max(0, run.endTime - run.startTime));
  useEffect(() => {
    if (!going) {
      outcome.current?.scrollIntoView({ block: "nearest" });
    }
  }, [going]);
  return (
    <div ref={outcome} className="tool-outcome" role="group" aria-label="Outcome">
      {run.phase === "done" && (
        <wa-callout variant="success" className="enter" role="status">
          <span slot="icon">
            <FontAwesomeIcon icon={faCircleCheck} />
          </span>
          <div className="tool-done">
            {done}
            <span className="text-quiet">It took {took}.</span>
          </div>
        </wa-callout>
      )}
      {run.phase === "cancelled" && (
        <wa-callout variant="neutral" className="enter" role="status">
          <span slot="icon">
            <FontAwesomeIcon icon={faBan} />
          </span>
          <strong>Cancelled after {took}.</strong> {kept}
        </wa-callout>
      )}
      {run.phase === "failed" && (
        <ErrorCallout title={title} error={error} onRetry={onRetry}>
          {kept && <span className="callout-next">{kept}</span>}
        </ErrorCallout>
      )}
    </div>
  );
}

/**
 * RunView is a dump or a restore while it runs and once it has stopped: the command line as run, the bytes so
 * far and the seconds, the tool's own messages as they come, and at the end what became of it. `done` is what a
 * clean run says of what it made.
 */
export function RunView({
  run,
  words,
  done,
  onRetry,
}: {
  run: Run;
  words: Words;
  done: ReactNode;
  onRetry: () => void;
}) {
  const log = useRef<HTMLPreElement>(null);
  const going = running(run);
  const tool = toolOf(run.command) || "the tool";

  // The newest line is kept in sight unless the customer has scrolled back to read an older one.
  const followed = useRef(true);
  useEffect(() => {
    const el = log.current;
    if (el && followed.current) {
      el.scrollTop = el.scrollHeight;
    }
  }, [run.lines]);

  const exit = run.ended && run.ended.exitCode !== 0 ? run.ended.exitCode : undefined;
  // A run refused before its tool started, a file that is there already, left nothing behind to speak of.
  const ran = run.command !== "";
  return (
    <div className="tool-run" data-busy={going ? "true" : undefined} aria-busy={going}>
      {going && (
        <Going label={words.doing}>
          {run.phase === "cancelling" ? `Stopping ${tool}…` : `${words.doing}…`}
          {run.bytes > 0n && ` ${formatBytes(run.bytes)} ${words.counted}.`}
        </Going>
      )}
      <Outcome
        run={run}
        done={done}
        kept={ran ? words.kept : undefined}
        title={
          exit !== undefined
            ? `${tool} stopped with exit code ${exit}`
            : ran
              ? words.failed
              : words.refused
        }
        error={run.error ?? new Error(saidLast(run, tool))}
        onRetry={onRetry}
      />
      {ran && (
        <div className="tool-command">
          <div className="tool-command-head">
            <span className="eyebrow">Command</span>
            <wa-copy-button value={run.command} copy-label="Copy the command"></wa-copy-button>
          </div>
          <pre className="tool-command-line" aria-label="Command line" tabIndex={0}>
            {run.command}
          </pre>
        </div>
      )}
      {(going || ran) && (
        <div className="tool-log">
          <span className="eyebrow">
            {tool === "the tool" ? "Output" : `${tool}'s output`}
            {run.cut > 0 && `, the last ${formatCount(run.lines.length)} lines`}
          </span>
          <pre
            ref={log}
            className="tool-output"
            role="log"
            aria-label="The tool's output"
            tabIndex={0}
            onScroll={(e) => {
              const el = e.currentTarget;
              followed.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
            }}
          >
            {run.lines.length > 0 ? (
              run.lines.join("\n")
            ) : (
              <span className="text-quiet">
                {going
                  ? "Nothing yet: a tool may say little until it ends."
                  : "The tool wrote nothing."}
              </span>
            )}
          </pre>
        </div>
      )}
    </div>
  );
}
