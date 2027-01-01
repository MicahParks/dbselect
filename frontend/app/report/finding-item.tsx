import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import { isFieldSet } from "@bufbuild/protobuf";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useId } from "react";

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
import { cautionsOf, dayText, statementOf } from "./model";

const does: Record<IndexAction, string> = {
  [IndexAction.UNSPECIFIED]: "To run it",
  [IndexAction.CREATE]: "To create it",
  [IndexAction.CHANGE]: "To change it",
  [IndexAction.DROP]: "To drop it",
};

/** Evidence is what the database says that makes an index a finding: in words, never by a color alone. */
function Evidence({
  finding: f,
  report,
  shared,
}: {
  finding: IndexFinding;
  report: IndexReport;
  shared: readonly string[];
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
      facts.push(`The server suggested it for ${countOf(Number(f.seeks), "seek")}`);
      break;
  }
  if (f.writes > 0n && f.kind !== IndexFindingKind.FOREIGN_KEY) {
    facts.push(`${countOf(Number(f.writes), "write")} kept it up to date`);
  }
  facts.push(
    ...cautionsOf(f)
      .filter((said) => !shared.includes(said))
      .map((said) => said.replace(/\.$/, "")),
  );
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
      {f.kind === IndexFindingKind.MISSING && <span className="chip chip-quiet">untested</span>}
      {f.early && <span className="chip chip-quiet">too early to say</span>}
      <span className="finding-facts">
        {facts.map((fact, i) => (
          <span key={i}>{fact}.</span>
        ))}
      </span>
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
  const statement = statementOf(f, form);
  const compares = f.coveringIndex !== "" && f.coveringDefinition !== "";
  const shows = statement !== undefined || f.definition !== "";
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
    </span>
  );
  return (
    <li id={id} className="diff-group">
      <div className="diff finding" data-off={statement ? undefined : ""}>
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
        <Evidence finding={f} report={report} shared={shared} />
        <span className="finding-actions">
          {shows && (
            <wa-button
              size="s"
              appearance="plain"
              aria-expanded={open}
              aria-controls={open ? detail : undefined}
              onClick={() => onOpen(!open)}
            >
              <span slot="start">
                <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
              </span>
              {open ? "Hide SQL" : "Show SQL"}
              <span className="wa-visually-hidden"> of {name}</span>
            </wa-button>
          )}
          <wa-button size="s" appearance="plain" onClick={() => onHide(!hidden)}>
            {hidden ? "Show again" : "Hide"}
            <span className="wa-visually-hidden"> {name}</span>
          </wa-button>
        </span>
        {open && (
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
              !compares && <Side title="This index" sql={f.definition} />
            )}
          </div>
        )}
      </div>
    </li>
  );
}
