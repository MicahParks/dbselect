import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import type WaButton from "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import { faArrowLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowLeft";
import { faMagnifyingGlassChart } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassChart";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import type {
  PassedQueries,
  QueryStatistic,
  QueryStatistics,
} from "~/gen/dbselect/v1/index_report_pb";
import { onCtrlEnter, typed } from "~/lib/events";
import { countOf, formatCount } from "~/lib/text";
import { running } from "~/tools/lifecycle";
import { useWorkspace } from "~/workspace/context";
import { tabHref, tabTitle, useTabs } from "~/workspace/store";
import { oneLine, outcomeText, queryKey, toPlan } from "./model";
import { useReport, type ReportStore } from "./store";
import { Gap, Note, Remedy } from "./what-was-read";

/** SHOWN is the most queries drawn under one reason. */
const SHOWN = 20;

/** PlanSlowest plans the slowest queries of a list, and says how far it is. */
export function PlanSlowest({
  store,
  statistics,
}: {
  store: ReportStore;
  statistics: QueryStatistics | undefined;
}) {
  const { planning } = useReport(store);
  const queries = toPlan(statistics?.queries ?? []);
  const busy = running(planning);
  const planButton = useRef<WaButton>(null);
  const cancelButton = useRef<WaButton>(null);
  // The button pressed gives way to Cancel and comes back after: the keyboard goes with it, or it is left on nothing.
  const follows = useRef(false);
  useEffect(() => {
    if (follows.current) {
      const button = (busy ? cancelButton : planButton).current;
      follows.current = busy;
      // A button just drawn has nothing inside it to focus until its first update.
      void button?.updateComplete.then(() => button.focus());
    }
  }, [busy]);
  if (busy) {
    const { planned = 0, total = 0 } = planning.progress ?? {};
    return (
      <div className="section-head-actions">
        <Busy>
          {planning.phase === "cancelling"
            ? "Cancelling…"
            : total > 1
              ? `Planned ${formatCount(planned)} of ${countOf(total, "query", "queries")}…`
              : "Planning the query…"}
        </Busy>
        <wa-button
          ref={(button: WaButton | null) => {
            cancelButton.current = button;
          }}
          size="s"
          appearance="outlined"
          disabled={planning.phase === "cancelling"}
          onClick={() => store.stopPlanning()}
          onBlur={(e) => {
            if (e.relatedTarget) {
              follows.current = false;
            }
          }}
        >
          Cancel
        </wa-button>
      </div>
    );
  }
  if (queries.length === 0) {
    return null;
  }
  return (
    <div className="section-head-actions">
      <wa-button
        ref={(button: WaButton | null) => {
          planButton.current = button;
        }}
        size="s"
        appearance="outlined"
        title="Ask the server how it would run them, without running any, to see which index each lacks"
        onClick={() => {
          follows.current = true;
          store.plan({ queries, allMillis: statistics?.allMillis });
        }}
      >
        <span slot="start">
          <FontAwesomeIcon icon={faMagnifyingGlassChart} />
        </span>
        {queries.length === 1
          ? "Plan the slowest query"
          : `Plan the ${formatCount(queries.length)} slowest queries`}
      </wa-button>
    </div>
  );
}

/** noList says why there are no slowest queries to plan together, empty where there are or where it is said already. */
function noList(engine: Engine, read: boolean, statistics: QueryStatistics | undefined): string {
  if (engine === Engine.SQLITE) {
    return "";
  }
  if (!read) {
    return "Run report lists the slowest queries, to plan them together.";
  }
  if (!statistics) {
    return "The slowest queries were not read, so there are none to plan together: What was read says why.";
  }
  return toPlan(statistics.queries).length === 0
    ? "The server lists no query that an index may help."
    : "";
}

/** ToPlan is what the missing indexes are found from, and a statement of the customer's own to plan. */
export function ToPlan({
  store,
  statistics,
  read,
}: {
  store: ReportStore;
  statistics: QueryStatistics | undefined;
  /** read is a report read, whose slowest queries may be planned. */
  read: boolean;
}) {
  const { connection, store: workspace } = useWorkspace();
  const navigate = useNavigate();
  const tabs = useTabs(workspace);
  const { planning, suggested, statement, asked } = useReport(store);
  const busy = running(planning);
  const found = suggested?.found;
  const from = tabs.find((t) => t.id === asked);
  // own is a planning this box began: its button shows it and keeps the keyboard, where a disabled one lets it go.
  const [own, setOwn] = useState(false);
  useEffect(() => {
    if (!busy) {
      setOwn(false);
    }
  }, [busy]);
  const plan = () => {
    if (statement.trim() !== "" && !busy) {
      setOwn(true);
      store.plan({ statement });
    }
  };
  const cancelled = planning.phase === "cancelled" ? "Planning was cancelled. " : "";
  return (
    <>
      <p className="stage-note">
        An index is suggested from the plan of a query. No query is run and no index is made: each
        one is an untested candidate, to try on a copy of the data first.
        {connection.engine === Engine.SQLITE &&
          " SQLite keeps no statistics of queries, so write one. Up to 10,000 rows of each large table it names are read, to see how many a condition keeps."}
      </p>
      <div className="plan-own">
        <wa-textarea
          className="mono-value"
          label="A query to plan"
          hint="A query that reads, or an UPDATE or DELETE of one table with a WHERE. Ctrl+Enter plans it."
          size="s"
          rows={2}
          resize="auto"
          spellcheck={false}
          value={statement}
          onInput={(e) => store.set({ statement: typed(e) })}
          onKeyDown={onCtrlEnter(plan)}
        ></wa-textarea>
        <div className="plan-own-actions">
          <wa-button
            size="s"
            appearance="outlined"
            loading={busy && own}
            disabled={(busy && !own) || statement.trim() === ""}
            onClick={plan}
          >
            Suggest indexes
          </wa-button>
          {from && (
            <wa-button
              size="s"
              appearance="plain"
              onClick={() => void navigate(tabHref(connection.id, from))}
            >
              <span slot="start">
                <FontAwesomeIcon icon={faArrowLeft} />
              </span>
              Back to {tabTitle(from)}
            </wa-button>
          )}
        </div>
      </div>
      {planning.phase === "failed" && (
        <ErrorCallout title="The queries could not be planned" error={planning.error} />
      )}
      {found?.gaps.map((gap, i) => (
        <Gap key={i} gap={gap} />
      ))}
      {found?.notes.map((note) => (
        <Note key={note}>{note}</Note>
      ))}
      {!busy && (
        <p className="stage-note" role="status">
          {cancelled}
          {found
            ? `${cancelled === "" ? "" : "What is below is from before. "}${outcomeText(found)}`
            : `No query has been planned yet. ${noList(connection.engine, read, statistics)}`}
        </p>
      )}
    </>
  );
}

/** PassedOver are the queries that nothing is suggested for, under the reason for each. */
export function PassedOver({ passed, open }: { passed: readonly PassedQueries[]; open: boolean }) {
  const queries = passed.reduce((n, p) => n + p.queries.length, 0);
  if (queries === 0) {
    return null;
  }
  return (
    <wa-details
      appearance="outlined"
      summary={`${countOf(queries, "query", "queries")} passed over, and why`}
      open={open}
    >
      <ul className="passed-over">
        {passed.map((p) => (
          <li key={p.reason + p.remedy}>
            <span className="passed-reason">
              <strong>{p.reason}</strong>
              {queries > 1 && (
                <span className="text-quiet">{countOf(p.queries.length, "query", "queries")}</span>
              )}
            </span>
            {p.queries.slice(0, SHOWN).map((q: QueryStatistic) => (
              <span key={queryKey(q) + q.query} className="passed-query mono" title={q.query}>
                {oneLine(q.query)}
              </span>
            ))}
            {p.queries.length > SHOWN && (
              <span className="text-quiet">and {formatCount(p.queries.length - SHOWN)} more</span>
            )}
            {p.remedy !== "" && (
              <>
                <Remedy title="What would let it be judged" sql={p.remedy} />
                <span>dbSelect does not run this.</span>
              </>
            )}
          </li>
        ))}
      </ul>
    </wa-details>
  );
}
