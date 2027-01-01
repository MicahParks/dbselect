import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/drawer/drawer.js";
import { faRoute } from "@fortawesome/sharp-solid-svg-icons/faRoute";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useState } from "react";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { Busy } from "~/components/feedback";
import type { LargeReads, SourceRead } from "~/gen/dbselect/v1/across_pb";
import { own } from "~/lib/events";
import { countOf, formatBytes, formatCount, listOf } from "~/lib/text";
import type { QueryRun, StatementRun } from "~/workspace/runs";
import { largeWords, totalsOf } from "./model";
import { useSources } from "./open";
import { OpenSources } from "./open-sources";
import { Notices } from "./plan";
import { ReadsList } from "./reads";

/** came is what a statement's reads have brought in all: how many rows of how many connections, and their size. */
function came(reads: SourceRead[]): string {
  const totals = totalsOf(reads);
  const parts = [
    countOf(totals.connections, "connection"),
    `${formatCount(totals.rows)} ${totals.rows === 1n ? "row" : "rows"} read`,
  ];
  if (totals.bytes > 0n) {
    parts.push(formatBytes(totals.bytes));
  }
  return parts.join(" · ");
}

/** goingOf is what the query bar says of a run across connections while it lasts. */
export function goingOf(run: QueryRun | undefined): ReactNode {
  const reads = run?.statements.findLast((s) => s.reads && s.reads.length > 0)?.reads;
  if (!reads) {
    return undefined;
  }
  return (
    <>
      <span className="across-going">{came(reads)}</span>
      <span className="across-going-short" aria-hidden="true">
        {formatCount(totalsOf(reads).rows)} read
      </span>
    </>
  );
}

/**
 * ReadsWait is what a statement across connections shows until its first row: each connection's read, with the
 * rows and bytes that have come from it. Nothing of a statement that reads one connection alone.
 */
export function ReadsWait({
  statement,
  fallback,
}: {
  statement: StatementRun;
  fallback: ReactNode;
}) {
  const sources = useSources().data ?? [];
  const reads = statement.reads ?? [];
  if (reads.length === 0) {
    return fallback;
  }
  return (
    <div className="across-wait">
      <Busy>Reading {countOf(totalsOf(reads).connections, "connection")}</Busy>
      <ReadsList reads={reads} sources={sources} phase="live" />
    </div>
  );
}

/**
 * ReadsChip stands among a result's facts: how many connections the statement read. It opens what each was sent,
 * with the rows and bytes each returned, for whoever wants to check.
 */
export function ReadsChip({ statement, reading }: { statement: StatementRun; reading: boolean }) {
  const [open, setOpen] = useState(false);
  const sources = useSources(open).data ?? [];
  const reads = statement.reads ?? [];
  if (reads.length === 0) {
    return null;
  }
  const totals = totalsOf(reads);
  const notices = statement.notices ?? [];
  return (
    <>
      <button
        type="button"
        className="chip chip-menu across-reads-chip"
        onClick={() => setOpen(true)}
        title="What each connection was sent"
      >
        <FontAwesomeIcon icon={faRoute} />
        {totals.connections}
        <span className="across-chip-words">
          {totals.connections === 1 ? " connection" : " connections"}
        </span>
        {notices.length > 0 && <FontAwesomeIcon icon={faTriangleExclamation} />}
        <span className="wa-visually-hidden">
          : what each was sent
          {notices.length > 0 ? `, and ${countOf(notices.length, "notice")}` : ""}
        </span>
      </button>
      <wa-drawer
        className="across-drawer"
        label="What each connection was sent"
        placement="end"
        light-dismiss
        open={open}
        onwa-after-hide={own(() => setOpen(false))}
      >
        {open && (
          <div className="across-sent">
            <p className="across-sent-sum">
              {reading ? "So far: " : ""}
              {came(reads)}
              {totals.times > BigInt(reads.length)
                ? ` · ${countOf(Number(totals.times), "statement")} sent`
                : ""}
            </p>
            {notices.length > 0 && <Notices notices={notices} />}
            <ReadsList reads={reads} sources={sources} phase={reading ? "live" : "done"} />
          </div>
        )}
      </wa-drawer>
    </>
  );
}

/** ReadNotices are a finished statement's notices, over its rows: what may have compared differently than expected. */
export function ReadNotices({ statement }: { statement: StatementRun }) {
  const notices = statement.notices ?? [];
  if (notices.length === 0) {
    return null;
  }
  return (
    <div className="across-result-notices" role="note">
      <FontAwesomeIcon icon={faTriangleExclamation} />
      <Notices notices={notices} />
    </div>
  );
}

/**
 * LargeQuestion asks before a statement reads a large table: which table, how many of its rows, why, and what to
 * write to read less. Nothing has run.
 */
export function LargeQuestion({
  asks,
  onRun,
  onCancel,
}: {
  asks: LargeReads | undefined;
  onRun: () => void;
  onCancel: () => void;
}) {
  // The words stay while the dialog closes.
  const [last, setLast] = useState(asks);
  if (asks && asks !== last) {
    setLast(asks);
  }
  const shown = asks ?? last;
  const sources = useSources(shown !== undefined).data ?? [];
  const words = shown && largeWords(shown, sources);
  return (
    <ConfirmDialog
      open={asks !== undefined}
      title="Read a large table?"
      confirmLabel="Run anyway"
      variant="brand"
      width="36rem"
      onConfirm={onRun}
      onCancel={onCancel}
    >
      {words && (
        <div className="across-large">
          <p>
            This statement reads {words.size} of <strong className="mono">{words.table}</strong>
            {words.held ? " and holds them in memory before its first row shows" : ""}. Nothing has
            run yet.
          </p>
          {words.why.length > 0 && (
            <ul className="across-large-why">
              {words.why.map((sentence) => (
                <li key={sentence}>{sentence}</li>
              ))}
            </ul>
          )}
          <p>{words.filter}</p>
        </div>
      )}
    </ConfirmDialog>
  );
}

/** ClosedNotice says that nothing ran because the statement names saved connections that are not open. */
export function ClosedNotice({
  names,
  onOpened,
  onDismiss,
}: {
  names: string[];
  /** onOpened is told once one of them is open. */
  onOpened: () => void;
  onDismiss: () => void;
}) {
  return (
    <wa-callout variant="warning" className="across-closed" role="alert">
      <span slot="icon">
        <FontAwesomeIcon icon={faTriangleExclamation} />
      </span>
      <strong>Nothing ran</strong>
      <p>
        The statement names {listOf(names)}, which {names.length === 1 ? "is" : "are"} saved and not
        open. Open {names.length === 1 ? "it" : "them"} and the statement runs.
      </p>
      <div className="across-closed-actions">
        <OpenSources names={names} onOpened={onOpened} />
        <wa-button size="s" appearance="plain" onClick={onDismiss}>
          Dismiss
        </wa-button>
      </div>
    </wa-callout>
  );
}
