import { faCircleStop } from "@fortawesome/sharp-solid-svg-icons/faCircleStop";
import { faSpinnerThird } from "@fortawesome/sharp-solid-svg-icons/faSpinnerThird";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { useEffect, useId, useRef, useState, type ReactNode } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { EmptyState } from "~/components/feedback";
import { TabPanel, Tabs } from "~/components/tabs";
import { ExplainMode } from "~/gen/dbselect/v1/dbselect_service_pb";
import { DumpSqlLine, RunWaits } from "~/dump/query-words";
import { ExportAll } from "~/grid/export-tool";
import { ranStatement } from "~/tools/export";
import { openExport } from "~/tools/open";
import { useUnit } from "./context";
import { Messages } from "./messages";
import type { ErrorPlace } from "./error-place";
import type { QueryRun, StatementRun } from "./runs";
import { StatementView } from "./statement-view";
import { numbered, resultViews, rowsText, type ResultView } from "./views";

/**
 * ResultsPane is what a query tab's last run left: nothing yet, a wait, a failure to send, or each statement's
 * result, in tabs where there are several. waiting is a run that has lasted long enough to say so. onCountAll runs
 * one of the run's statements again, alone, to count every row of its result.
 */
export function ResultsPane({
  run,
  waiting,
  notice,
  empty,
  place,
  onRetry,
  onCountAll,
}: {
  run: QueryRun | undefined;
  waiting: boolean;
  notice?: ReactNode;
  /** empty stands where nothing has run yet, in place of the shortcuts. */
  empty?: ReactNode;
  place?: ErrorPlace;
  onRetry?: () => void;
  onCountAll?: (statement: StatementRun) => void;
}) {
  const unit = useUnit();
  const frame = useRef<HTMLElement>(null);
  const ended = run && run.status !== "running" ? run.queryId : undefined;
  useEffect(() => {
    const el = frame.current;
    if (!ended || !el || matchMedia("(prefers-reduced-motion: reduce)").matches) {
      return;
    }
    const duration =
      parseFloat(getComputedStyle(el).getPropertyValue("--wa-transition-normal")) || 160;
    el.animate([{ opacity: 0.4 }, { opacity: 1 }], { duration, easing: "ease-out" });
  }, [ended]);
  return (
    <section
      ref={frame}
      className="results"
      aria-label="Results"
      data-busy={waiting}
      aria-busy={run?.status === "running"}
    >
      {notice && <div className="results-notice">{notice}</div>}
      {!run && empty ? (
        <div className="results-state">{empty}</div>
      ) : !run ? (
        <div className="results-state">
          <EmptyState
            icon={faTerminal}
            title={`Run a ${unit} to see its result`}
            actions={
              <dl className="shortcut-list results-keys">
                <div className="shortcut">
                  <dt>
                    <kbd>Ctrl</kbd>
                    <kbd>Enter</kbd>
                  </dt>
                  <dd>Run the selection, or the {unit} at the cursor</dd>
                </div>
                <div className="shortcut">
                  <dt>
                    <kbd>Ctrl</kbd>
                    <kbd>Shift</kbd>
                    <kbd>Enter</kbd>
                  </dt>
                  <dd>Run every {unit}</dd>
                </div>
                <div className="shortcut">
                  <dt>
                    <kbd>Ctrl</kbd>
                    <kbd>Space</kbd>
                  </dt>
                  <dd>Complete a name</dd>
                </div>
                <div className="shortcut">
                  <dt>
                    <kbd>Ctrl</kbd>
                    <kbd>K</kbd>
                  </dt>
                  <dd>Find a table, a saved query, or an action</dd>
                </div>
              </dl>
            }
          >
            <DumpSqlLine fallback={`Each ${unit}'s rows arrive here as the database sends them.`} />
          </EmptyState>
        </div>
      ) : run.error ? (
        <div className="results-state">
          <ErrorCallout
            title={`The ${unit} could not be sent`}
            error={run.error}
            onRetry={onRetry}
          />
        </div>
      ) : run.statements.length === 0 && run.said.length > 0 ? (
        <Messages run={run} />
      ) : run.statements.length === 0 ? (
        <div className="results-state">
          {run.status === "running" ? (
            <div className="results-wait">
              <RunWaits sql={run.sql} />
            </div>
          ) : run.status === "cancelled" ? (
            <EmptyState icon={faCircleStop} title="Cancelled">
              The run was stopped before a {unit} ran.
            </EmptyState>
          ) : (
            <EmptyState icon={faTerminal} title={`No ${unit} to run`}>
              The text that ran holds no {unit}: only comments, or nothing.
            </EmptyState>
          )}
        </div>
      ) : (
        <Statements run={run} place={place} onCountAll={onCountAll} />
      )}
    </section>
  );
}

const MESSAGES = "messages";

function tabText(view: ResultView, unit: string): string {
  const { statement } = view;
  if (view.several) {
    return view.result ? rowsText(view) : "failed";
  }
  if (view.status === "failed") {
    return "failed";
  }
  // A read that ended at the rows kept has no command tag: its tab says how far it was read.
  return statement.commandTag || (view.capped ? rowsText(view) : numbered(unit, statement.index));
}

/**
 * exportAll opens the export of every row of a view's statement, where the binary can run it again for a file:
 * one that ran as itself, not for its plan, and returned one result set.
 */
function exportAll(run: QueryRun, view: ResultView): (() => void) | undefined {
  if (run.explain !== ExplainMode.UNSPECIFIED || view.several || !view.result) {
    return undefined;
  }
  // The file is of the result it is asked for on, whatever the fields hold by now.
  const { parameters, asWritten } = run;
  const names = view.statement.parameters;
  return () =>
    openExport({ ...ranStatement(run.sql, view.statement), parameters, asWritten, names });
}

function Statements({
  run,
  place,
  onCountAll,
}: {
  run: QueryRun;
  place?: ErrorPlace;
  onCountAll?: (statement: StatementRun) => void;
}) {
  const base = useId();
  const unit = useUnit();
  const views = resultViews(run.statements);
  const [picked, setPicked] = useState<{ run: string; key: string }>();
  const says = run.said.length > 0;
  const chosen = picked?.run === run.queryId ? picked.key : undefined;
  const shown =
    chosen !== undefined && (views.some((v) => v.key === chosen) || (says && chosen === MESSAGES))
      ? chosen
      : (views.find((v) => v.status === "failed") ?? views[0]!).key;
  const several = views.length > 1 || says;
  const strip = useRef<HTMLDivElement>(null);
  useEffect(() => {
    strip.current
      ?.querySelector('[aria-selected="true"]')
      ?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [shown]);
  if (!several) {
    return (
      <ExportAll value={exportAll(run, views[0]!)}>
        <StatementView view={views[0]!} run={run} place={place} alone onCountAll={onCountAll} />
      </ExportAll>
    );
  }
  const live = run.status === "running";
  return (
    <>
      <div ref={strip} className="results-strip">
        <Tabs
          label="Statements"
          base={base}
          className="results-tabs"
          active={shown}
          onChange={(key) => setPicked({ run: run.queryId, key })}
          tabs={[
            ...views.map((v) => ({
              name: v.key,
              label: `${v.number} ${tabText(v, unit)}`,
              icon:
                v.status === "failed"
                  ? faTriangleExclamation
                  : v.status === "running" && live
                    ? faSpinnerThird
                    : undefined,
            })),
            ...(says ? [{ name: MESSAGES, label: "Messages" }] : []),
          ]}
        />
      </div>
      {says && (
        <TabPanel base={base} name={MESSAGES} active={shown === MESSAGES} className="results-panel">
          <Messages run={run} />
        </TabPanel>
      )}
      {views.map((v) => (
        <TabPanel
          key={v.key}
          base={base}
          name={v.key}
          active={v.key === shown}
          className="results-panel"
        >
          <ExportAll value={exportAll(run, v)}>
            <StatementView view={v} run={run} place={place} onCountAll={onCountAll} />
          </ExportAll>
        </TabPanel>
      ))}
    </>
  );
}
