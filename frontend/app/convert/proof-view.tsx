import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/progress-bar/progress-bar.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { faListCheck } from "@fortawesome/sharp-solid-svg-icons/faListCheck";
import { faTableRows } from "@fortawesome/sharp-solid-svg-icons/faTableRows";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMemo, useState } from "react";
import { useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { Elapsed } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { Capability, type Connection } from "~/gen/dbselect/v1/connection_pb";
import { can } from "~/lib/engine";
import { own } from "~/lib/events";
import { fileNameOf } from "~/lib/download";
import { countOf, formatCount } from "~/lib/text";
import { SavePath } from "~/tools/parts";
import { useWorkspace } from "~/workspace/context";
import { compareHref, type Conversion as Asked } from "~/workspace/store";
import { useDrop } from "./drop";
import { LeftBehind, remaindersOf } from "./left-behind";
import { changedText, made, verdictOf } from "./model";
import { RunRow, standingOf, useFocused } from "./run-view";
import type { Conversion, ConvertState } from "./store";
import type { Names } from "./view";

/** ReportDialog asks where the conversion's report is written, and writes it. */
function ReportDialog({
  open,
  store,
  names,
  onClose,
}: {
  open: boolean;
  store: Conversion;
  names: Names;
  onClose: () => void;
}) {
  const [file, setFile] = useState({ path: "", chosen: "" });
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<unknown>();
  const named = `${fileNameOf(`${names.source} to ${names.target}`, "conversion")}.html`;
  const save = () => {
    setSaving(true);
    setError(undefined);
    store
      .report(file.path, file.chosen !== "" && file.chosen === file.path)
      .then((path) => {
        notify(`Saved the report as ${path}.`);
        onClose();
      })
      .catch(setError)
      .finally(() => setSaving(false));
  };
  return (
    <wa-dialog
      label="Save the conversion's report"
      className="confirm-dialog"
      open={open}
      light-dismiss
      onwa-after-hide={own(onClose)}
    >
      <div className="stage-form">
        <p className="stage-note">
          One HTML file: the tables, the types chosen, the counts, and what was left behind with its
          source. No row's values.
        </p>
        <SavePath
          named={named}
          extension=".html"
          value={file.path}
          onChange={(change) => setFile((now) => ({ ...now, ...change }))}
        />
        {error !== undefined && (
          <ErrorCallout title="The report could not be saved" error={error} />
        )}
      </div>
      <wa-button slot="footer" appearance="plain" onClick={onClose}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        disabled={file.path.trim() === "" || saving}
        loading={saving}
        onClick={save}
      >
        Save report
      </wa-button>
    </wa-dialog>
  );
}

/**
 * ProofView is a conversion once it ended: what was made, and each table's two sides read again and compared,
 * so the copy is shown to be whole and not taken to be.
 */
export function ProofView({
  store,
  state,
  names,
  source,
  asked,
}: {
  store: Conversion;
  state: ConvertState;
  names: Names;
  source: Connection | undefined;
  asked: Asked;
}) {
  const { connection } = useWorkspace();
  const navigate = useNavigate();
  const heading = useFocused();
  const drop = useDrop(store, state, names);
  const [reporting, setReporting] = useState(false);
  const { run, proof } = state;
  const tables = useMemo(() => run.plan?.tables ?? [], [run.plan]);
  const converted = tables.map((_, place) => run.tables[place]);
  const whole = converted.filter(made);
  const failed = tables.flatMap((_, place) =>
    run.tables[place] && run.tables[place].error !== "" ? [place] : [],
  );
  const stopped = failed.every((place) => standingOf(run, place) === "stopped");
  const proofs = Object.values(proof.proofs);
  const unread = proofs.filter((p) => p.error !== "");
  const comparing = proof.phase === "running";
  const compared = proof.phase === "done";
  const copied = whole.reduce((sum, t) => sum + t.rows, 0n);
  const equal = proofs.reduce((sum, p) => sum + (p.whole && p.same ? p.targetRows : p.equal), 0n);
  const differing = proofs.reduce((sum, p) => sum + p.missing + p.changed + p.extra, 0n);
  const changed = changedText(whole);
  const remainders = useMemo(
    () => [...remaindersOf(run.plan), ...Object.values(run.tables).flatMap((t) => t.leftBehind)],
    [run.plan, run.tables],
  );
  const readTime = proof.done?.readTime;
  const read = readTime ? new Date(Number(readTime.seconds) * 1000).toLocaleTimeString() : "";
  const verdict = verdictOf(tables.length, converted, proofs);
  const title = comparing
    ? "Comparing every row"
    : compared
      ? verdict.title
      : "Copied, not compared";
  const good = compared && verdict.good;
  // Nothing may come for a while: a database that will not read a table just made in a snapshot waits first.
  const waiting = proofs.length === 0 && Object.keys(proof.reading).length === 0;
  const rowsRead = Object.values(proof.reading).reduce((sum, r) => sum + r.sourceRows, 0n);
  const compares =
    source !== undefined &&
    can(connection, Capability.DATA_COMPARE) &&
    can(source, Capability.DATA_COMPARE);
  const compareData = () => void navigate(compareHref(connection.id, { ...asked, view: "data" }));
  const plan = () => store.set({ view: "plan" });

  const items: ToolbarItem[] = [
    {
      id: "report",
      label: "Save report…",
      icon: faFloppyDisk,
      place: "pinned",
      variant: "brand",
      why: "The tables, the types chosen, the counts, and what was left behind with its source. No row's values.",
      onSelect: () => setReporting(true),
    },
    {
      id: "again",
      label: compared || comparing ? "Compare again" : "Compare every row",
      icon: faArrowsRotate,
      disabled: comparing || whole.length === 0,
      why: "Read both sides of every converted table again",
      onSelect: () => store.prove(),
    },
    ...(compares
      ? [
          {
            id: "data",
            label: "Compare data…",
            icon: faTableRows,
            why: "Later, find and copy only the rows that changed",
            onSelect: compareData,
          },
        ]
      : []),
    { id: "plan", label: "Back to the plan", icon: faListCheck, onSelect: plan },
    ...(drop.able
      ? [
          {
            id: "drop",
            label: "Drop the tables this made…",
            icon: faTrash,
            place: "more" as const,
            variant: "danger" as const,
            onSelect: drop.ask,
          },
        ]
      : []),
  ];

  useCommands((): Command[] => [
    {
      id: "convert:report",
      group: "This conversion",
      label: "Save report",
      icon: faFloppyDisk,
      keywords: "html export proof document",
      run: () => setReporting(true),
    },
    {
      id: "convert:plan",
      group: "This conversion",
      label: "Back to the plan",
      icon: faListCheck,
      keywords: "tables columns types change",
      run: plan,
    },
    ...(failed.length > 0
      ? [
          {
            id: "convert:rest",
            group: "This conversion",
            label: "Convert the rest",
            icon: faArrowsRotate,
            keywords: "again retry remaining failed",
            run: () => store.rest(),
          },
        ]
      : []),
  ]);

  return (
    <>
      <Toolbar label="Proof" items={items} />
      {comparing && (
        <div className="data-progress">
          <div className="tool-progress">
            <wa-progress-bar
              label="Comparing every row"
              indeterminate={waiting}
              value={waiting || whole.length === 0 ? 0 : (100 * proofs.length) / whole.length}
            ></wa-progress-bar>
            <span className="tool-progress-text" role="status">
              <span>
                {waiting
                  ? `Reading ${names.source} and ${names.target} again…`
                  : `${proofs.length} of ${countOf(whole.length, "table")} compared · ${countOf(Number(rowsRead), "row")} read`}
              </span>
              <Elapsed />
            </span>
          </div>
          <wa-button size="s" appearance="outlined" onClick={() => store.stopProving()}>
            Stop comparing
          </wa-button>
        </div>
      )}
      <div className="pane-scroll compare-scroll" tabIndex={-1}>
        <div className="data-synced convert-proof enter">
          <h2
            ref={heading}
            tabIndex={-1}
            className="data-synced-title"
            data-tone={good ? undefined : comparing ? "busy" : "quiet"}
          >
            <FontAwesomeIcon
              icon={good ? faCircleCheck : comparing ? faArrowsRotate : faTriangleExclamation}
            />
            <span>{title}</span>
          </h2>
          {compared && (
            <p className="stage-note">
              Every row of {names.source} was read again and compared with {names.target}
              {read !== "" && `, ${read}`}.
            </p>
          )}
          {proof.phase === "failed" && (
            <ErrorCallout
              title="The rows could not be compared"
              error={proof.error}
              onRetry={() => store.prove()}
            />
          )}
          {proof.phase === "idle" && (
            <wa-callout variant="neutral" role="status">
              The rows were not compared, so nothing here proves the copy.
              <div className="form-actions">
                <wa-button
                  size="s"
                  appearance="outlined"
                  disabled={whole.length === 0}
                  onClick={() => store.prove()}
                >
                  Compare every row
                </wa-button>
              </div>
            </wa-callout>
          )}
          {failed.length > 0 && (
            <section className="data-part">
              <div className="section-head">
                <h3 className="eyebrow">{stopped ? "Stopped" : "Failed"}</h3>
                <span className={stopped ? "chip chip-warning" : "chip chip-danger"}>
                  {formatCount(failed.length)}
                </span>
                <wa-button size="s" appearance="outlined" onClick={() => store.rest()}>
                  Convert the rest
                </wa-button>
              </div>
              <ul className="diff-list" aria-label="Tables not converted">
                {failed.map((place) => (
                  <RunRow
                    key={place}
                    table={tables[place]!}
                    converted={run.tables[place]}
                    going={undefined}
                    standing={standingOf(run, place)}
                    ended
                    names={names}
                  />
                ))}
              </ul>
            </section>
          )}
          <dl className="fact-tiles">
            <div className="fact-tile">
              <dt className="eyebrow">Tables</dt>
              <dd>
                {whole.length} of {tables.length}
              </dd>
            </div>
            <div className="fact-tile">
              <dt className="eyebrow">Rows copied</dt>
              <dd>{formatCount(copied)}</dd>
            </div>
            <div className="fact-tile">
              <dt className="eyebrow">Rows equal</dt>
              <dd>{compared ? formatCount(equal) : "not compared"}</dd>
            </div>
            <div className="fact-tile">
              <dt className="eyebrow">Changed as planned</dt>
              <dd>{changed || "none"}</dd>
            </div>
            <div className="fact-tile">
              <dt className="eyebrow">Rows that differ</dt>
              <dd>{compared ? formatCount(differing) : "not compared"}</dd>
            </div>
            <div className="fact-tile">
              <dt className="eyebrow">Left behind</dt>
              <dd>{formatCount(remainders.length)}</dd>
            </div>
          </dl>
          <div className="data-table-scroll">
            <table className="data-table">
              <caption>What was converted</caption>
              <thead>
                <tr>
                  <th scope="col">Table</th>
                  <th scope="col" className="data-table-num">
                    Rows in source
                  </th>
                  <th scope="col" className="data-table-num">
                    Rows in target
                  </th>
                  <th scope="col" className="data-table-num">
                    Equal
                  </th>
                  <th scope="col">Changed as planned</th>
                  <th scope="col" className="data-table-num">
                    Differ
                  </th>
                  <th scope="col">Proof</th>
                </tr>
              </thead>
              <tbody>
                {tables.map((table, place) => {
                  const t = run.tables[place];
                  const p = proof.proofs[place];
                  const differs = p ? p.missing + p.changed + p.extra : 0n;
                  return (
                    <tr key={table.source}>
                      <th scope="row" className="mono">
                        {table.target}
                      </th>
                      <td className="data-table-num mono">{p ? formatCount(p.sourceRows) : ""}</td>
                      <td className="data-table-num mono">
                        {p ? formatCount(p.targetRows) : t && made(t) ? formatCount(t.rows) : ""}
                      </td>
                      <td className="data-table-num mono">
                        {p && !p.whole ? formatCount(p.equal) : ""}
                      </td>
                      <td>{t ? changedText([t]) : ""}</td>
                      <td className="data-table-num mono">
                        {p && !p.whole ? formatCount(differs) : ""}
                      </td>
                      <td>
                        {!made(t) ? (
                          t && standingOf(run, place) === "failed" ? (
                            <span className="chip chip-danger">failed</span>
                          ) : (
                            <span className="chip chip-quiet">{t ? "stopped" : "not started"}</span>
                          )
                        ) : !p ? (
                          <span className="chip chip-quiet">
                            {comparing ? "comparing" : "not compared"}
                          </span>
                        ) : p.error !== "" ? (
                          <span className="chip chip-danger" title={p.error}>
                            not compared
                          </span>
                        ) : p.same ? (
                          <span className="chip chip-success">equal</span>
                        ) : (
                          <span className="chip chip-danger">differs</span>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          {unread.map((p) => (
            <p key={p.table} className="stage-note">
              <span className="mono">{tables[p.table]?.target}</span> was not compared:{" "}
              <span className="mono">{p.error}</span>
            </p>
          ))}
          {proof.done?.notes.map((note) => (
            <p key={note} className="stage-note">
              {note}
            </p>
          ))}
          <LeftBehind remainders={remainders} notes={run.plan?.notes ?? []} none />
        </div>
      </div>
      <ReportDialog
        open={reporting}
        store={store}
        names={names}
        onClose={() => setReporting(false)}
      />
      {drop.dialog}
    </>
  );
}
