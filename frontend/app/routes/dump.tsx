import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { faCircleQuestion } from "@fortawesome/sharp-solid-svg-icons/faCircleQuestion";
import { faFileZipper } from "@fortawesome/sharp-solid-svg-icons/faFileZipper";
import { faPause } from "@fortawesome/sharp-solid-svg-icons/faPause";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { type ReactNode, useEffect, useRef } from "react";
import { Navigate, useLocation } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { EmptyState } from "~/components/feedback";
import {
  brokeAt,
  countOfItems,
  cutTable,
  dumpQuery,
  foundSoFar,
  cutByFile,
  isBroken,
  isUnsettled,
  lostTables,
  missingWords,
  nameOf,
  percentOf,
  readOf,
  toolOf,
} from "~/dump/model";
import { NotUnderstood, PassedOver } from "~/dump/items";
import { SearchTables } from "~/dump/search-tables";
import type { Focus } from "~/dump/status";
import { DumpCallout, DumpChanged } from "~/dump/table-notice";
import { isDump } from "~/files/model";
import { type Dump, DumpState } from "~/gen/dbselect/v1/dump_pb";
import { label } from "~/lib/session";
import { countOf, formatBytes, formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";

/** DumpTab is This dump: what the file is, whether it is whole, and what of it was read, passed over, and not understood. */
export default function DumpTab() {
  const { connection, store } = useWorkspace();
  const on = isDump(connection);
  const {
    data: dump,
    error,
    refetch,
    isFetching,
  } = useQuery({
    ...dumpQuery(connection.id),
    enabled: on,
  });
  useEffect(() => {
    if (on) {
      store.openDump();
    }
  }, [store, on]);

  const pane = useRef<HTMLDivElement>(null);
  const { state, key } = useLocation() as { state: { focus?: Focus } | null; key: string };
  const known = dump !== undefined && dump !== null;
  // A way here from elsewhere names what it leads to.
  const focus = state?.focus;
  useEffect(() => {
    const show = (part: Focus) => {
      const at = pane.current?.querySelector<HTMLElement>(`[data-part="${part}"]`);
      at?.focus({ preventScroll: part === "head" });
      at?.scrollIntoView({ block: "nearest" });
    };
    if (focus !== undefined) {
      show(focus);
      return;
    }
    // A dump just opened leaves nothing in focus once the dialog it was opened from is gone: its name takes it.
    const settle = () =>
      window.setTimeout(() => {
        if (document.activeElement === document.body) {
          show("head");
        }
      });
    const dialog = document.querySelector("wa-dialog[open]");
    if (!dialog) {
      settle();
      return;
    }
    dialog.addEventListener("wa-after-hide", settle);
    return () => dialog.removeEventListener("wa-after-hide", settle);
  }, [key, known, focus]);

  if (!on) {
    return <Navigate to={`/c/${connection.id}`} replace />;
  }
  return (
    <div ref={pane} className="tab-pane dump-pane">
      <header className="pane-head">
        <h1 className="pane-title" tabIndex={-1} data-part="head">
          <span className="truncate">{dump ? nameOf(dump) : label(connection)}</span>
        </h1>
        {dump?.structureOnly && <span className="chip">structure only</span>}
        {dump?.dataOnly && <span className="chip">data only</span>}
      </header>
      {error ? (
        <div className="pane-state">
          <ErrorCallout
            title="The dump could not be read"
            error={error}
            onRetry={() => void refetch()}
            retrying={isFetching}
          />
        </div>
      ) : dump ? (
        <Said dump={dump} />
      ) : (
        <div className="pane-scroll dump-sections" aria-busy="true">
          <wa-skeleton effect="sheen" style={{ width: "40%" }}></wa-skeleton>
          <wa-skeleton effect="sheen" className="dump-skeleton-tiles"></wa-skeleton>
        </div>
      )}
    </div>
  );
}

function Said({ dump }: { dump: Dump }) {
  const none = dump.tables.length === 0 && !isUnsettled(dump);
  const passed = countOfItems(dump.passedOver);
  const unread = countOfItems(dump.notUnderstood);
  return (
    <>
      {dump.changed !== "" && <DumpChanged dump={dump} />}
      {isBroken(dump) && <Broken dump={dump} />}
      <div className="pane-scroll dump-sections">
        <Verdict dump={dump} />
        <Tiles dump={dump} />
        <p className="stage-note">
          This is a file, not a server. dbSelect reads it where it lies: nothing in it runs, it is
          never changed, and nothing of it is copied to disk.
        </p>
        {none ? (
          <EmptyState icon={faTable} title="No table in this dump">
            {nameOf(dump)} holds {countOf(Number(dump.statements), "statement")} and none makes a
            table.
          </EmptyState>
        ) : (
          <>
            <Part name="read" title="Read">
              <div className="dump-counts">
                <Found dump={dump} count={dump.tables.length} one="table" />
                <Found dump={dump} count={dump.rows} one="row" />
                <Found dump={dump} count={dump.views} one="view" />
                <Found dump={dump} count={dump.routines} one="function" />
                <Found dump={dump} count={dump.sequences} one="sequence" />
                <Found dump={dump} count={dump.indexes} one="index" many="indexes" />
              </div>
            </Part>
            <Part name="search" title="Search every table">
              <SearchTables dump={dump} />
            </Part>
          </>
        )}
        <Part
          name="passed-over"
          title="Passed over"
          chip={passed > 0n && <span className="chip">{foundSoFar(dump, passed)}</span>}
        >
          {passed === 0n ? (
            <p className="stage-note">
              {isUnsettled(dump) ? "Nothing so far." : "Nothing was passed over."}
            </p>
          ) : (
            <PassedOver dump={dump} />
          )}
        </Part>
        <Part
          name="not-understood"
          title="Not understood"
          chip={
            unread > 0n && <span className="chip chip-warning">{foundSoFar(dump, unread)}</span>
          }
        >
          {unread > 0n ? (
            <NotUnderstood dump={dump} />
          ) : isUnsettled(dump) ? (
            <p className="stage-note">Nothing so far. {percentOf(dump)}% of the file is read.</p>
          ) : isBroken(dump) ? (
            <p className="stage-note">Every statement as far as the file goes was understood.</p>
          ) : (
            <EmptyState icon={faCircleCheck} title="Everything was understood">
              Every statement of {nameOf(dump)} was read or is listed under Passed over.
            </EmptyState>
          )}
        </Part>
      </div>
    </>
  );
}

/** Part is a section of This dump under its name, which a way there focuses. */
function Part({
  name,
  title,
  chip,
  children,
}: {
  name: string;
  title: string;
  chip?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="dump-part" aria-label={title}>
      <header className="section-head">
        <h2 className="eyebrow" tabIndex={-1} data-part={name}>
          {title}
        </h2>
        {chip}
      </header>
      {children}
    </section>
  );
}

function Found({
  dump,
  count,
  one,
  many = `${one}s`,
}: {
  dump: Dump;
  count: number | bigint;
  one: string;
  many?: string;
}) {
  return count === 0 || count === 0n ? null : (
    <span className="chip chip-name">
      {foundSoFar(dump, count)} {Number(count) === 1 ? one : many}
    </span>
  );
}

function Verdict({ dump }: { dump: Dump }) {
  const [icon, tone, words] = verdictOf(dump);
  return (
    <p className="dump-verdict" data-tone={tone}>
      <FontAwesomeIcon icon={icon} fixedWidth />
      <span>{words}</span>
    </p>
  );
}

function verdictOf(dump: Dump) {
  const tool = toolOf(dump);
  switch (dump.state) {
    case DumpState.WHOLE:
      return [faCircleCheck, "good", `Whole: it ends as ${tool} ends a dump.`] as const;
    case DumpState.CUT:
      return [faTriangleExclamation, "bad", "Cut short."] as const;
    case DumpState.DAMAGED:
      return [faTriangleExclamation, "bad", "Damaged: it can't be read to its end."] as const;
    case DumpState.UNMARKED:
      return [
        faCircleQuestion,
        "plain",
        `Its end is not marked: ${tool} writes no last line, so dbSelect can't tell whether it is whole.`,
      ] as const;
    case DumpState.STOPPED:
      return [
        faPause,
        "plain",
        `Reading was stopped at ${percentOf(dump)}%: whether it is whole is known at its end.`,
      ] as const;
  }
  return [faFileZipper, "plain", "Being read: whether it is whole is known at its end."] as const;
}

/** Broken says over the whole tab where a dump breaks off, and which tables have no rows for it. */
function Broken({ dump }: { dump: Dump }) {
  const byFile = cutByFile(dump);
  const lost = byFile ? dump.tables.filter((t) => t.error !== "") : lostTables(dump);
  const cut = cutTable(dump);
  return (
    <DumpCallout variant="danger">
      <p>
        {dump.state === DumpState.DAMAGED ? (
          <>
            <strong>
              {nameOf(dump)} can't be read past {brokeAt(dump)}%
            </strong>
            : {dump.error}.
          </>
        ) : (
          <>
            <strong>{nameOf(dump)} is cut short.</strong>
          </>
        )}
        {dump.state === DumpState.CUT && !byFile && (
          <>
            {" "}
            It ends
            {dump.endLine > 0n && ` at line ${formatCount(dump.endLine)}`}
            {cut !== "" && (
              <>
                , inside <span className="mono">{cut}</span>
              </>
            )}
            , without the line {toolOf(dump)} writes last.
          </>
        )}{" "}
        {missingWords(dump)}
      </p>
      {lost.length > 0 && (
        <wa-details appearance="plain" className="dump-fold">
          <span slot="summary">
            {byFile
              ? `${countOf(lost.length, "table")} not whole here`
              : `${countOf(lost.length, "table has", "tables have")} no rows here`}
          </span>
          <ul className="dump-lost mono">
            {lost.map((t) => (
              <li key={`${t.schema}.${t.name}`}>
                {t.name}
                {t.error !== "" && `: ${t.error}`}
              </li>
            ))}
          </ul>
        </wa-details>
      )}
    </DumpCallout>
  );
}

function Tiles({ dump }: { dump: Dump }) {
  const from = [dump.server, dump.database].filter((s) => s !== "").join(", ");
  const facts: [string, string][] = [
    ["Made by", dump.madeBy],
    ["From", from],
    ["Made", dump.madeAt],
    ["Format", dump.format],
    ["Compression", dump.compression],
    ["Size", formatBytes(dump.size)],
    ["Encoding", dump.encoding],
    ["Read", isUnsettled(dump) ? `${percentOf(dump)}% · ${readOf(dump)}` : readWhole(dump)],
  ];
  return (
    <dl className="fact-tiles dump-tiles">
      {facts.map(([name, value]) => (
        <div key={name} className="fact-tile">
          <dt className="eyebrow">{name}</dt>
          <dd className={value === "" ? "text-quiet" : undefined}>{value || "not stated"}</dd>
        </div>
      ))}
    </dl>
  );
}

function readWhole(dump: Dump): string {
  return dump.format === "custom archive"
    ? "each table as it is opened"
    : isBroken(dump)
      ? `${formatBytes(dump.readBytes)}, as far as it goes`
      : "to its end";
}
