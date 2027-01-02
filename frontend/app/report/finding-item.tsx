import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import { isFieldSet } from "@bufbuild/protobuf";
import type { Timestamp } from "@bufbuild/protobuf/wkt";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type CSSProperties, type ReactNode, useId } from "react";

import {
  IndexAction,
  IndexFindingKind,
  IndexFindingSchema,
  type IndexFinding,
  type IndexReport,
  type IndexStatementForm,
} from "~/gen/dbselect/v1/index_report_pb";
import { countOf, formatBytes, formatCount } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import {
  cautionsOf,
  type Cost,
  costOf,
  costText,
  dayText,
  oneLine,
  partText,
  scanText,
  shareOf,
  statementOf,
} from "./model";

const does: Record<IndexAction, string> = {
  [IndexAction.UNSPECIFIED]: "To run it",
  [IndexAction.CREATE]: "To create it",
  [IndexAction.CHANGE]: "To change it",
  [IndexAction.DROP]: "To drop it",
};

/** Tried is what came of planning a query with the index though it is not there, and plainly that nothing did. */
function Tried({ finding: f, cost }: { finding: IndexFinding; cost: Cost | undefined }) {
  if (f.triedWith === "") {
    return (
      <span className="text-quiet">
        Not tried. Nothing planned the query with it, so whether the planner would use it is not
        known.
      </span>
    );
  }
  return (
    <>
      {cost && (
        <>
          <span className="wa-visually-hidden">
            {cost.before} now, {cost.after} with the index.
          </span>
          <span className="finding-cost" aria-hidden="true">
            <span>now</span>
            <span className="finding-cost-bar" data-now=""></span>
            <span className="mono">{cost.before}</span>
            <span>with the index</span>
            <span
              className="finding-cost-bar"
              style={{ "--part": cost.part } as CSSProperties}
            ></span>
            <span className="mono">{cost.after}</span>
          </span>
        </>
      )}
      <span>
        {f.triedWith} planned {f.queries.length === 1 ? "the query" : "the first query"} with the
        index, which the planner would use. An estimate, not a run.
      </span>
    </>
  );
}

/**
 * Plan is what a suggestion rests on, each fact under its own name: the query, its plan now, and the index tried or not.
 * The query is one line until the finding is open, and whole then.
 */
function Plan({
  finding: f,
  allMillis,
  since,
  cautions,
  open,
  queryId,
}: {
  finding: IndexFinding;
  allMillis: number;
  since?: Timestamp;
  cautions: readonly string[];
  open: boolean;
  queryId: string;
}) {
  const first = f.queries[0]!;
  const share = shareOf(f, allMillis);
  const others = f.queries.length - 1;
  const suggested = f.kind === IndexFindingKind.MISSING;
  const cost = f.triedWith === "" ? undefined : costOf(first);
  const size = isFieldSet(f, IndexFindingSchema.field.tableBytes) ? f.tableBytes : undefined;
  const beside = [
    others > 0 && `and ${countOf(others, "other")}`,
    share !== undefined && `${partText(share)} of the time of all queries`,
  ].filter((said) => said !== false);
  const table = [
    f.tableRows > 0n && countOf(Number(f.tableRows), "row"),
    size !== undefined && formatBytes(size),
  ].filter((said) => said !== false);
  return (
    <dl className="finding-plan">
      <div>
        <dt className="eyebrow">For {countOf(f.queries.length, "query", "queries")}</dt>
        <dd id={queryId}>
          {open ? (
            <SqlText text={first.query?.query ?? ""} label="The query it is for" />
          ) : (
            <span className="finding-query mono">{oneLine(first.query?.query ?? "")}</span>
          )}
          {beside.length > 0 && <span className="text-quiet">{beside.join(", ")}</span>}
        </dd>
      </div>
      <div>
        <dt className="eyebrow">The plan now</dt>
        <dd>{scanText(first)}.</dd>
      </div>
      {suggested && (
        <div>
          <dt className="eyebrow">{cost ? "Estimated cost" : "With the index"}</dt>
          <dd>
            <Tried finding={f} cost={cost} />
          </dd>
        </div>
      )}
      {suggested && (table.length > 0 || f.tableWrites > 0n) && (
        <div>
          <dt className="eyebrow">The table</dt>
          <dd>
            {table.length > 0 && <span>{table.join(", ")}.</span>}
            {f.tableWrites > 0n && (
              <span>
                Its rows changed {countOf(Number(f.tableWrites), "time")}
                {since ? ` since ${dayText(since)}` : ""}, and each change would keep the index up
                to date.
              </span>
            )}
          </dd>
        </div>
      )}
      {f.widensIndex !== "" && (
        <div>
          <dt className="eyebrow">In place of</dt>
          <dd>
            <span>
              It widens <span className="mono">{f.widensIndex}</span>, which it would take the place
              of.
            </span>
          </dd>
        </div>
      )}
      {f.foreignKeys.length > 0 && (
        <div>
          <dt className="eyebrow">Foreign key</dt>
          <dd>
            <span>
              It serves <span className="mono">{f.foreignKeys.join(", ")}</span> too, which has no
              index.
            </span>
          </dd>
        </div>
      )}
      {cautions.length > 0 && (
        <div>
          <dt className="eyebrow">{suggested ? "Caution" : "What to change"}</dt>
          <dd>
            {cautions.map((said) => (
              <span key={said}>{said}</span>
            ))}
          </dd>
        </div>
      )}
    </dl>
  );
}

/** Evidence is what the database says that makes an index a finding: in words, never by a color alone. */
function Evidence({
  finding: f,
  report,
  shared,
  allMillis,
  open,
  queryId,
}: {
  finding: IndexFinding;
  report: IndexReport;
  shared: readonly string[];
  allMillis: number;
  open: boolean;
  queryId: string;
}) {
  const since = report.indexUse?.sinceTime;
  const servers = report.indexUse?.counted ?? 0;
  const other = <span className="mono">{f.coveringIndex}</span>;
  const table = (
    <span className="mono">
      {f.schema}.{f.table}
    </span>
  );
  const parent = f.referencedTable ? (
    <span className="mono">
      {f.referencedSchema}.{f.referencedTable}
    </span>
  ) : (
    "a table this login may not see"
  );
  const facts: ReactNode[] = [];
  switch (f.kind) {
    case IndexFindingKind.UNUSED:
      facts.push(
        f.lastUseTime
          ? `Not used since ${dayText(f.lastUseTime)}`
          : `Not used since the counters began${since ? `, ${dayText(since)}` : ""}`,
      );
      if (servers > 1) facts.push(`counted on ${countOf(servers, "server")}`);
      break;
    case IndexFindingKind.DUPLICATE:
      facts.push(<>Same definition as {other}</>);
      break;
    case IndexFindingKind.REDUNDANT:
      facts.push(<>Its columns are the start of {other}’s</>);
      if (f.uses > 0n) {
        facts.push(
          `It is smaller and was read ${countOf(Number(f.uses), "time")}, so a query may still choose it`,
        );
      }
      break;
    case IndexFindingKind.FOREIGN_KEY:
      facts.push(
        <>
          {table} <span className="mono">({f.columns.join(", ")})</span> references {parent}. No
          index starts with {f.columns.length === 1 ? "this column" : "these columns"}, so a delete
          on {f.referencedTable ? parent : "that table"} scans {table}
        </>,
      );
      if (f.parentDeletes > 0n) {
        facts.push(
          <>
            {countOf(Number(f.parentDeletes), "delete")} on {parent}
            {since ? ` since ${dayText(since)}` : ""}
          </>,
        );
      }
      break;
    case IndexFindingKind.MISSING:
    case IndexFindingKind.MISMATCH:
      if (f.queries.length === 0) {
        facts.push(`The server suggested it for ${countOf(Number(f.seeks), "seek")}`);
      }
      break;
  }
  const own = cautionsOf(f).filter((said) => !shared.includes(said));
  if (f.queries.length > 0) {
    return (
      <>
        {f.kind === IndexFindingKind.MISSING ? (
          <span className="chip chip-quiet">untested candidate</span>
        ) : (
          <span className="chip chip-quiet">comparison to change</span>
        )}
        <Plan
          finding={f}
          allMillis={allMillis}
          since={since}
          cautions={own}
          open={open}
          queryId={queryId}
        />
      </>
    );
  }
  if (f.writes > 0n && f.kind !== IndexFindingKind.FOREIGN_KEY) {
    facts.push(`${countOf(Number(f.writes), "write")} kept it up to date`);
  }
  facts.push(...own.map((said) => said.replace(/\.$/, "")));
  const size = isFieldSet(f, IndexFindingSchema.field.sizeBytes)
    ? f.sizeBytes
    : isFieldSet(f, IndexFindingSchema.field.tableBytes)
      ? f.tableBytes
      : undefined;
  return (
    <>
      {size !== undefined && <span className="chip chip-name">{formatBytes(size)}</span>}
      {f.kind === IndexFindingKind.FOREIGN_KEY && f.tableRows > 0n && (
        <span className="chip chip-name">{formatCount(f.tableRows)} rows</span>
      )}
      {f.kind === IndexFindingKind.INVALID && <span className="chip chip-warning">invalid</span>}
      {f.kind === IndexFindingKind.MISSING && (
        <span className="chip chip-quiet">untested candidate</span>
      )}
      {f.early && <span className="chip chip-quiet">too early to say</span>}
      <span className="finding-facts">
        {facts.map((fact, i) => (
          <span key={i}>{fact}.</span>
        ))}
      </span>
    </>
  );
}

/**
 * Why is what a suggested index rests on beyond its first query, which stands whole over it with its own figures: a
 * sentence for each column, and the other queries it came from.
 */
function Why({ finding: f, allMillis }: { finding: IndexFinding; allMillis: number }) {
  const others = f.queries.slice(1);
  return (
    <>
      {f.reasons.length > 0 && (
        <div className="finding-why">
          <span className="eyebrow">Why these columns, in this order</span>
          <ol>
            {f.reasons.map((reason) => (
              <li key={reason}>{reason}</li>
            ))}
          </ol>
        </div>
      )}
      {others.length > 0 && (
        <div className="finding-why">
          <span className="eyebrow">
            {others.length === 1 ? "Its other query" : "Its other queries"}
          </span>
          <ul>
            {others.map((q, i) => {
              const time = q.query?.totalMillis ?? 0;
              const said = [
                allMillis > 0 && time > 0 && `${partText(time / allMillis)} of the time`,
                scanText(q),
                costText(q),
              ].filter((text) => text !== false && text !== "");
              return (
                <li key={i}>
                  <SqlText text={q.query?.query ?? ""} label="Another query it is for" />
                  <span>{said.join("; ")}.</span>
                </li>
              );
            })}
          </ul>
        </div>
      )}
    </>
  );
}

function Side({ title, sql, copy }: { title: string; sql: string; copy?: string }) {
  return (
    <div className="diff-side">
      <div className="finding-side-head">
        <span className="eyebrow">{title}</span>
        {copy && <wa-copy-button value={sql} copy-label={copy}></wa-copy-button>}
      </div>
      <SqlText text={sql} label={title} />
    </div>
  );
}

/** FindingItem is one finding: its box, what the database says of it, and its statement with what takes it back. */
export function FindingItem({
  id,
  finding: f,
  report,
  shared,
  allMillis,
  form,
  checked,
  hidden,
  open,
  disabled,
  onCheck,
  onHide,
  onOpen,
}: {
  id: string;
  finding: IndexFinding;
  report: IndexReport;
  /** shared are the cautions its list says once, over it. */
  shared: readonly string[];
  /** allMillis is the time of every query of the list that a suggested index's are from, 0 where it is not known. */
  allMillis: number;
  form: IndexStatementForm;
  checked: boolean;
  hidden: boolean;
  open: boolean;
  disabled: boolean;
  onCheck: (on: boolean) => void;
  onHide: (on: boolean) => void;
  onOpen: (on: boolean) => void;
}) {
  const detail = useId();
  const query = useId();
  const statement = statementOf(f, form);
  const compares = f.coveringIndex !== "" && f.coveringDefinition !== "";
  const shows = statement !== undefined || f.definition !== "" || f.queries.length > 0;
  // A comparison to change has one query and nothing else to open: the query opens whole where it stands.
  const detailed =
    statement !== undefined ||
    f.definition !== "" ||
    f.widensDefinition !== "" ||
    f.reasons.length > 0 ||
    f.queries.length > 1;
  const opened = [f.queries.length > 0 && query, detailed && detail].filter((id) => id !== false);
  const what = f.kind === IndexFindingKind.MISMATCH ? "queries" : "SQL";
  const name = `${f.index} on ${f.schema}.${f.table}`;
  const named = (
    <span className="diff-name">
      <span className="diff-object mono">{f.index}</span>
      <span>
        on{" "}
        <span className="mono finding-table">
          {f.schema}.{f.table}
        </span>
      </span>
      {f.kind === IndexFindingKind.MISSING && f.columns.length > 0 && (
        <span className="mono finding-table">
          ({f.columns.join(", ")}){f.included.length > 0 && ` include (${f.included.join(", ")})`}
        </span>
      )}
    </span>
  );
  return (
    <li id={id} className="diff-group">
      <div
        className="diff finding"
        data-off={statement ? undefined : ""}
        data-planned={f.queries.length > 0 ? "" : undefined}
      >
        {statement ? (
          <wa-checkbox
            size="s"
            checked={checked}
            disabled={disabled}
            onInput={(e) => onCheck((e.target as WaCheckbox).checked)}
          >
            {named}
          </wa-checkbox>
        ) : (
          <span className="finding-unboxed">{named}</span>
        )}
        <Evidence
          finding={f}
          report={report}
          shared={shared}
          allMillis={allMillis}
          open={open}
          queryId={query}
        />
        <span className="finding-actions">
          {shows && (
            <wa-button
              size="s"
              appearance="plain"
              aria-expanded={open}
              aria-controls={open ? opened.join(" ") : undefined}
              onClick={() => onOpen(!open)}
            >
              <span slot="start">
                <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
              </span>
              {open ? `Hide ${what}` : `Show ${what}`}
              <span className="wa-visually-hidden"> of {name}</span>
            </wa-button>
          )}
          <wa-button size="s" appearance="plain" onClick={() => onHide(!hidden)}>
            {hidden ? "Show again" : "Hide"}
            <span className="wa-visually-hidden"> {name}</span>
          </wa-button>
        </span>
        {open && detailed && (
          <div id={detail} className="diff-detail">
            {compares && (
              <>
                <Side title="This index" sql={f.definition} />
                <Side title="The one that covers it" sql={f.coveringDefinition} />
              </>
            )}
            {statement ? (
              <>
                <Side
                  title={
                    statement.action === IndexAction.CHANGE && f.kind !== IndexFindingKind.INVALID
                      ? "To hide it first"
                      : does[statement.action]
                  }
                  sql={statement.sql}
                  copy="Copy the statement"
                />
                <Side
                  title={
                    statement.action === IndexAction.DROP ? "To bring it back" : "To take it back"
                  }
                  sql={statement.undo}
                  copy="Copy the statement"
                />
              </>
            ) : (
              !compares && f.definition !== "" && <Side title="This index" sql={f.definition} />
            )}
            {f.widensDefinition !== "" && (
              <Side title="The index it widens" sql={f.widensDefinition} />
            )}
            {f.queries.length > 0 && <Why finding={f} allMillis={allMillis} />}
          </div>
        )}
      </div>
    </li>
  );
}
