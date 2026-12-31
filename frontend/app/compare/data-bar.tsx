import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useEffect, useId, useMemo, useState } from "react";
import { useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { type Command, useCommands } from "~/components/palette";
import { countOf } from "~/lib/text";
import { running } from "~/tools/lifecycle";
import { useConfirmedWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";
import { CascadeDialog } from "./cascade-dialog";
import { tooLong } from "./data-run";
import { checkedIn, checkedWords, rowsOf } from "./data-selection";
import type { DataCompare, DataState } from "./data-store";
import { DeleteDialog } from "./delete-dialog";
import type { Frame } from "./frame";
import { ScriptDialog } from "./script-dialog";
import { SyncOutcome } from "./sync-outcome";

/**
 * DataBar is what the checked rows come to and the three things done with them: applied to the target in one
 * transaction, saved as a SQL file, or opened as SQL in a query tab. A read-only target is never applied to.
 */
export function DataBar({
  frame,
  store,
  state,
  movesSequences,
}: {
  frame: Frame;
  store: DataCompare;
  state: DataState;
  /** movesSequences is a target whose sequences a sync offers to move past the numbers it inserts. */
  movesSequences: boolean;
}) {
  const { connection, store: tabs } = useWorkspace();
  const navigate = useNavigate();
  const { run, selection, sync } = state;
  const { targetName } = frame;
  const checked = useMemo(() => checkedIn(selection, run), [selection, run]);
  const rows = rowsOf(checked);
  const what = checkedWords(checked);
  const syncing = running(sync);
  const applyId = useId();
  const sequencesId = useId();
  const [confirming, setConfirming] = useState(false);
  const [saving, setSaving] = useState({ open: false, round: 0 });

  const openSql = useMutation({
    mutationFn: () => store.script(),
    onSuccess: (text) => navigate(tabHref(connection.id, tabs.newQueryTab(text))),
  });
  const resetOpen = openSql.reset;
  useEffect(() => {
    // A box turned after a refusal answers it, as another way taken with the rows does.
    resetOpen();
  }, [selection, resetOpen]);
  const save = () => {
    resetOpen();
    setSaving((last) => ({ open: true, round: last.round + 1 }));
  };

  // The offer is made where the target numbers its own rows and rows are to be inserted.
  const offered = movesSequences && checked.insert > 0;
  const apply = () => {
    resetOpen();
    store.sync(offered && state.moveSequences);
  };
  const confirmed = useConfirmedWrite();
  // A delete is asked about by the name of what it deletes from: that dialog is the confirmation.
  const start = () =>
    checked.delete > 0
      ? setConfirming(true)
      : confirmed({
          title: `Apply ${countOf(rows, "row")} to ${targetName}`,
          confirmLabel: "Apply",
          lead: `This writes ${what} to ${countOf(checked.tables.length, "table")} of ${targetName}, in one transaction: every row is written, or none is.`,
          run: apply,
        });
  const able = rows > 0 && !syncing;

  useCommands((): Command[] =>
    able
      ? [
          ...(connection.readOnly
            ? []
            : [
                {
                  id: "data:apply",
                  group: "This compare",
                  label: `Apply ${countOf(rows, "row")}`,
                  detail: targetName,
                  icon: faPlay,
                  keywords: "sync write run rows data",
                  run: start,
                },
              ]),
          {
            id: "data:file",
            group: "This compare",
            label: "Save as SQL file…",
            detail: countOf(rows, "checked row"),
            icon: faFloppyDisk,
            keywords: "script export statements write",
            run: save,
          },
          {
            id: "data:sql",
            group: "This compare",
            label: "Open as SQL",
            detail: countOf(rows, "checked row"),
            icon: faTerminal,
            keywords: "statements query tab script",
            run: () => openSql.mutate(),
          },
        ]
      : syncing
        ? [
            {
              id: "data:stop",
              group: "This compare",
              label: "Stop the sync",
              detail: targetName,
              icon: faTriangleExclamation,
              keywords: "cancel abort roll back",
              run: () => store.stopSync(),
            },
          ]
        : [],
  );

  const body = sync.phase !== "idle" || openSql.error;
  return (
    <>
      <section
        className="compare-bar"
        aria-label="Checked rows"
        data-busy={syncing ? "true" : undefined}
      >
        {body && (
          <div className="compare-bar-body">
            <SyncOutcome store={store} state={state} targetName={targetName} />
            {openSql.error &&
              (tooLong(openSql.error) ? (
                <wa-callout variant="warning" role="alert">
                  <span slot="icon">
                    <FontAwesomeIcon icon={faTriangleExclamation} />
                  </span>
                  <strong>These rows are too many to open as SQL.</strong> A query tab is handed a
                  script of up to 1 MiB. A file takes them all.
                  <div className="form-actions">
                    <wa-button size="s" appearance="outlined" onClick={save}>
                      <span slot="start">
                        <FontAwesomeIcon icon={faFloppyDisk} />
                      </span>
                      Save as SQL file…
                    </wa-button>
                  </div>
                </wa-callout>
              ) : (
                <ErrorCallout
                  title="The rows could not be written as SQL"
                  error={openSql.error}
                  onRetry={() => openSql.mutate()}
                />
              ))}
          </div>
        )}
        <div className="compare-strip">
          <strong className="compare-count">
            {rows === 0 ? "Nothing checked" : `${countOf(rows, "row")} checked`}
          </strong>
          {rows > 0 && (
            <span className="compare-why data-summary">
              {what} in {countOf(checked.tables.length, "table")}
            </span>
          )}
          {checked.delete > 0 && (
            <span className="chip chip-danger">
              <FontAwesomeIcon icon={faTriangleExclamation} />
              {countOf(checked.delete, "delete")}
            </span>
          )}
          {offered && (
            <>
              <wa-checkbox
                id={sequencesId}
                size="s"
                checked={state.moveSequences}
                disabled={syncing}
                onInput={(e) => store.set({ moveSequences: (e.target as WaCheckbox).checked })}
              >
                Move sequences
              </wa-checkbox>
              <wa-tooltip for={sequencesId}>
                A row inserted with its number does not move the target's sequence. Ticked, each
                sequence is moved past the highest number inserted, so the next row the target
                numbers for itself does not collide with one of these.
              </wa-tooltip>
            </>
          )}
          <span className="compare-space"></span>
          {connection.readOnly && (
            <span className="compare-why">
              This session is read-only, so nothing is applied from it.
            </span>
          )}
          <span className="data-ways">
            <wa-button size="s" appearance="outlined" disabled={!able} onClick={save}>
              <span slot="start">
                <FontAwesomeIcon icon={faFloppyDisk} />
              </span>
              Save as SQL file…
            </wa-button>
            <wa-button
              size="s"
              appearance="outlined"
              disabled={!able}
              loading={openSql.isPending}
              onClick={() => openSql.mutate()}
            >
              <span slot="start">
                <FontAwesomeIcon icon={faTerminal} />
              </span>
              Open as SQL
            </wa-button>
          </span>
          {!connection.readOnly && (
            <>
              <wa-button
                id={applyId}
                size="s"
                variant="brand"
                className="cta"
                disabled={rows === 0}
                loading={syncing}
                onClick={start}
              >
                Apply {rows === 0 ? "rows" : countOf(rows, "row")}
              </wa-button>
              <wa-tooltip for={applyId}>
                {rows === 0
                  ? "Check a row to apply it"
                  : `Write them to ${targetName} in one transaction: every row, or none`}
              </wa-tooltip>
            </>
          )}
        </div>
      </section>
      <DeleteDialog
        open={confirming}
        targetName={targetName}
        targetSchema={frame.comparison.targetSchema}
        run={run}
        selection={selection}
        checked={checked}
        onApply={() => {
          setConfirming(false);
          apply();
        }}
        onClose={() => setConfirming(false)}
      />
      <CascadeDialog store={store} state={state} targetName={targetName} />
      <ScriptDialog
        open={saving.open}
        round={saving.round}
        store={store}
        rows={rows}
        what={what}
        name={`${frame.comparison.targetSchema || "data"}-sync.sql`}
        onClose={() => setSaving((last) => ({ ...last, open: false }))}
      />
    </>
  );
}
