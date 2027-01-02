import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faBan } from "@fortawesome/sharp-solid-svg-icons/faBan";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { faFilterSlash } from "@fortawesome/sharp-solid-svg-icons/faFilterSlash";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { faSliders } from "@fortawesome/sharp-solid-svg-icons/faSliders";
import { faSquare } from "@fortawesome/sharp-solid-svg-icons/faSquare";
import { faSquareCheck } from "@fortawesome/sharp-solid-svg-icons/faSquareCheck";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useId, useMemo, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { EmptyState } from "~/components/feedback";
import { FilterField } from "~/components/filter-field";
import { type Command, useCommands } from "~/components/palette";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { countOf, formatCount } from "~/lib/text";
import { running } from "~/tools/lifecycle";
import { Going } from "~/tools/run-view";
import { DataBar } from "./data-bar";
import { pairId, pairName } from "./data-plan";
import { compared, differing, progressOf, sameRows, sections } from "./data-run";
import { checkedIn, rowsOf, setTables, unsyncable } from "./data-selection";
import type { DataCompare, DataState } from "./data-store";
import { editNotes, NoteItems, unprovenSays } from "./excel-notes";
import { NotHeld } from "./not-held";
import { ReportDialog } from "./report-dialog";
import { countPairs } from "./files";
import type { Frame } from "./frame";
import { FailedItem, QuietItem, TableItem } from "./table-item";

/** Part is one part of a compare's tables under its name: those that failed, those that differ. */
function Part({
  title,
  count,
  tone,
  label,
  children,
}: {
  title: string;
  count: number;
  tone: "chip-danger" | "chip-highlight";
  /** label names the list. */
  label: string;
  children: ReactNode;
}) {
  return (
    <section className="data-part">
      <div className="section-head">
        <h2 className="eyebrow">{title}</h2>
        <span className={`chip ${tone}`}>{formatCount(count)}</span>
      </div>
      <ul className="diff-list" aria-label={label}>
        {children}
      </ul>
    </section>
  );
}

/** Fold is a part that needs no eye, counted on one line until it is opened: the tables that are the same. */
function Fold({
  open,
  onToggle,
  summary,
  label,
  children,
}: {
  open: boolean;
  onToggle: () => void;
  summary: string;
  label: string;
  children: ReactNode;
}) {
  const list = useId();
  return (
    <section className="data-part">
      <wa-button
        size="s"
        appearance="plain"
        className="data-fold"
        aria-expanded={open}
        aria-controls={open ? list : undefined}
        onClick={onToggle}
      >
        <span slot="start">
          <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
        </span>
        {summary}
      </wa-button>
      {open && (
        <ul id={list} className="diff-list" aria-label={label}>
          {children}
        </ul>
      )}
    </section>
  );
}

/**
 * DataResults is a compare of rows while it runs and once it has: the tables that could not be compared and
 * those that differ first, each with its exact counts and its boxes, the rest counted on a line, and under them
 * what the checked rows come to.
 */
export function DataResults({
  frame,
  store,
  state,
  movesSequences,
  onReopen,
}: {
  frame: Frame;
  store: DataCompare;
  state: DataState;
  movesSequences: boolean;
  /** onReopen opens the compare's files again as they are now, where a side has any, and compares. */
  onReopen?: () => void;
}) {
  const { run, selection, needle, sync } = state;
  const [unreadOpen, setUnreadOpen] = useState(false);
  const [reporting, setReporting] = useState({ open: false, round: 0, place: 0 });
  const { files } = frame;
  const filed = files.source || files.target;
  const going = running(run);
  const held = run.phase === "done" && !state.lost;
  const parts = useMemo(() => sections(run, needle), [run, needle]);
  const every = useMemo(() => sections(run, ""), [run]);
  const checked = useMemo(() => checkedIn(selection, run), [selection, run]);
  const total = run.results.reduce((sum, r) => sum + (r ? differing(r) : 0n), 0n);
  const filtered = needle.trim() !== "";
  const frozen = files.target || !held || running(sync) || every.differ.length === 0;
  const check = (on: boolean, deletes = false) =>
    store.check(setTables(selection, parts.differ, on, deletes));
  const again = () => store.again();
  const change = () => store.set({ editing: true, needle: "" });
  // With nothing to check or to find, the two ways on stand with the news instead of over it.
  const matched = held && every.differ.length === 0 && every.failed.length === 0;
  const exported = run.tables.length === 1 && run.tables[0]!.exported !== undefined;
  // A table that failed is answered where it is narrowed: its key, its conditions.
  const fix = (place: number) =>
    store.set({ editing: true, needle: "", folds: [pairId(run.tables[place]!)] });
  const unproven = files.target
    ? []
    : every.differ.filter(
        (place) =>
          run.results[place]?.unproven &&
          unsyncable(run.tables[place], "update", run.results[place]) === "",
      );
  const shown = parts.failed.length + parts.differ.length + parts.same.length + parts.unread.length;
  const reading = run.reading && run.tables[run.reading.table];

  const boxes: ToolbarItem[] = [
    {
      id: "all",
      label: "Check all",
      icon: faSquareCheck,
      why: `Every insert and update${filtered ? " of the tables shown" : ""}: deletes stay as they are`,
      disabled: frozen,
      onSelect: () => check(true),
    },
    {
      id: "none",
      label: "Check none",
      icon: faSquare,
      why: filtered ? "Untick every row of the tables shown" : "Untick every row",
      disabled: frozen,
      onSelect: () => check(false),
    },
  ];
  // A pair whose differences are all listed is reported too: a file is what others are sent.
  const reports = (files.source && held ? every.differ : []).map((place) => ({
    id: `report-${place}`,
    label:
      every.differ.length === 1
        ? "Save report…"
        : `Save report of ${pairName(run.tables[place]!)}…`,
    icon: faFloppyDisk,
    disabled: running(sync),
    save: () => setReporting((last) => ({ open: true, round: last.round + 1, place })),
  }));

  const items: ToolbarItem[] = [
    {
      id: "filter",
      grow: true,
      basis: 9,
      slot: (
        <FilterField
          label="Filter the tables"
          placeholder="Filter by table…"
          value={needle}
          onChange={(next) => store.set({ needle: next })}
        />
      ),
    },
    ...(files.target ? [] : boxes),
    {
      id: "again",
      label: "Compare again",
      icon: faArrowsRotate,
      why: "Read the same tables again",
      disabled: going || running(sync),
      onSelect: again,
    },
    {
      id: "tables",
      label: files.target ? "Change setup" : "Change tables",
      icon: faSliders,
      why: "Which tables are compared, and each one's columns, key, and conditions",
      onSelect: change,
    },
    ...reports.map(({ save, ...item }) => ({
      ...item,
      why: "Write every difference to a CSV file, not only those listed",
      place: files.target ? undefined : ("more" as const),
      onSelect: save,
    })),
    ...(files.target
      ? []
      : [
          {
            id: "deletes",
            label: "Check deletes too",
            icon: faTriangleExclamation,
            place: "more" as const,
            why: "Every row that can be written, the rows only the target has deleted from it",
            disabled: frozen,
            onSelect: () => check(true, true),
          },
        ]),
  ];

  useCommands((): Command[] => [
    ...reports
      .filter((r) => !r.disabled)
      .map(({ id, label, icon, save }) => ({
        id: `data:${id}`,
        group: "This compare",
        label,
        icon,
        keywords: "export csv file differences write",
        run: save,
      })),
    ...(going
      ? [
          {
            id: "data:cancel",
            group: "This compare",
            label: "Cancel the compare",
            icon: faBan,
            keywords: "stop abort",
            run: () => store.cancel(),
          },
        ]
      : [
          {
            id: "data:again",
            group: "This compare",
            label: "Compare again",
            detail: `${frame.sourceName} → ${frame.targetName}`,
            icon: faArrowsRotate,
            keywords: "refresh reload read rows diff",
            run: again,
          },
        ]),
    {
      id: "data:tables",
      group: "This compare",
      label: "Change the tables compared",
      icon: faSliders,
      keywords: "pick narrow columns key where setup",
      run: change,
    },
    ...(frozen
      ? []
      : [
          {
            id: "data:all",
            group: "This compare",
            label: "Check all",
            icon: faSquareCheck,
            keywords: "tick select all inserts updates",
            run: () => check(true),
          },
          {
            id: "data:none",
            group: "This compare",
            label: "Check none",
            icon: faSquare,
            keywords: "untick clear select none",
            run: () => check(false),
          },
          {
            id: "data:deletes",
            group: "This compare",
            label: "Check deletes too",
            icon: faTriangleExclamation,
            keywords: "tick select all delete rows",
            run: () => check(true, true),
          },
        ]),
  ]);

  const unkept = `${run.results.some(Boolean) ? "What was read is shown. " : ""}A compare that does not finish is not kept, so its rows are neither listed nor written.`;
  return (
    <>
      {!matched && (
        <Toolbar
          label="Row differences"
          items={items}
          end={
            held &&
            !files.target &&
            total > 0n && (
              <span role="status">
                {formatCount(rowsOf(checked))} of {formatCount(total)} checked
              </span>
            )
          }
        />
      )}
      {going && (
        <div className="data-progress">
          <Going label="Comparing the rows" value={progressOf(run)}>
            {run.phase === "cancelling"
              ? "Stopping…"
              : run.tables.length === 0
                ? "Reading the tables…"
                : `${formatCount(compared(run))} of ${countPairs(run.tables.length, files)} compared.`}
            {reading &&
              run.phase === "running" &&
              (files.target
                ? ` ${pairName(reading)}: ${Math.floor(100 * (run.reading?.done ?? 0))}% done.`
                : files.source && run.reading?.sourceRows === 0n
                  ? ` ${pairName(reading)}: the file is being put in the key's order.`
                  : ` ${pairName(reading)}: ${formatCount(run.reading?.sourceRows ?? 0n)} of the source's rows and ${formatCount(run.reading?.targetRows ?? 0n)} of the target's read.`)}
            {filed && " Nothing is listed until both sides are read to their end."}
          </Going>
          <wa-button
            size="s"
            appearance="outlined"
            loading={run.phase === "cancelling"}
            onClick={() => store.cancel()}
          >
            Cancel the compare
          </wa-button>
        </div>
      )}
      {run.notes.map((note) => (
        <p key={note} className="pane-note">
          {note}
        </p>
      ))}
      <div className="pane-scroll compare-scroll data-results" tabIndex={-1}>
        {run.phase === "failed" && (
          <ErrorCallout title="The compare did not finish" error={run.error} onRetry={again}>
            <span className="callout-next">{unkept}</span>
          </ErrorCallout>
        )}
        {run.phase === "cancelled" && (
          <wa-callout variant="neutral" role="status">
            <span slot="icon">
              <FontAwesomeIcon icon={faBan} />
            </span>
            <strong>The compare was cancelled.</strong> {unkept}
            <div className="form-actions">
              <wa-button size="s" appearance="outlined" onClick={again}>
                <span slot="start">
                  <FontAwesomeIcon icon={faArrowsRotate} />
                </span>
                Compare again
              </wa-button>
            </div>
          </wa-callout>
        )}
        {held &&
          unproven.map((place) => (
            <wa-callout key={place} variant="warning" role="status">
              <span slot="icon">
                <FontAwesomeIcon icon={faTriangleExclamation} />
              </span>
              <strong>Nothing starts checked: look at each row before you check it.</strong>{" "}
              {unprovenSays(run.tables[place]!, run.results[place]!)}
            </wa-callout>
          ))}
        {matched ? (
          <EmptyState
            icon={faCircleCheck}
            title={exported ? "No edits in the file" : "The rows match"}
            actions={
              <>
                <wa-button appearance="outlined" onClick={again}>
                  <span slot="start">
                    <FontAwesomeIcon icon={faArrowsRotate} />
                  </span>
                  Compare again
                </wa-button>
                <wa-button appearance="outlined" onClick={change}>
                  {files.target ? "Change setup" : "Change tables"}
                </wa-button>
              </>
            }
          >
            {exported ? (
              <>
                {countOf(Number(sameRows(run, every.same)), "row")} of the file{" "}
                {sameRows(run, every.same) === 1n ? "is" : "are"} as exported, or as the table is
                now, in the columns compared.
                <ul className="data-notes">
                  <NoteItems notes={editNotes(run.tables[0], run.results[0])} />
                </ul>
              </>
            ) : filed ? (
              <>
                {countOf(Number(sameRows(run, every.same)), "row")}, the same on both sides in the
                columns compared.
              </>
            ) : (
              <>
                {run.tables.length === 1
                  ? `${pairName(run.tables[0]!)} holds`
                  : `Each of the ${formatCount(run.tables.length)} tables compared holds`}{" "}
                the same rows in {frame.sourceName} and {frame.targetName}:{" "}
                {countOf(Number(sameRows(run, every.same)), "row")}, in the columns compared.
              </>
            )}
          </EmptyState>
        ) : (
          shown === 0 &&
          run.tables.length > 0 && (
            <EmptyState
              icon={faFilterSlash}
              title="No table matches"
              actions={
                <wa-button appearance="outlined" onClick={() => store.set({ needle: "" })}>
                  Clear the filter
                </wa-button>
              }
            >
              None of the {countPairs(run.tables.length, files)} names “{needle.trim()}”.
            </EmptyState>
          )
        )}
        {parts.failed.length > 0 && (
          <Part
            title="Not compared"
            count={parts.failed.length}
            tone="chip-danger"
            label="Tables that failed"
          >
            {parts.failed.map((place) => (
              <FailedItem key={place} state={state} place={place} onFix={fix} onReopen={onReopen} />
            ))}
          </Part>
        )}
        {parts.differ.length > 0 && (
          <Part
            title="Differ"
            count={parts.differ.length}
            tone="chip-highlight"
            label="Tables that differ"
          >
            {parts.differ.map((place) => (
              <TableItem
                key={place}
                store={store}
                state={state}
                place={place}
                held={held}
                files={files}
              />
            ))}
          </Part>
        )}
        {parts.unread.length > 0 && (
          <Fold
            open={unreadOpen}
            onToggle={() => setUnreadOpen(!unreadOpen)}
            summary={`${countPairs(parts.unread.length, files)} ${going ? "still to compare" : "not compared"}`}
            label="Tables not compared yet"
          >
            {parts.unread.map((place) => (
              <QuietItem key={place} state={state} place={place} />
            ))}
          </Fold>
        )}
        {parts.same.length > 0 && (
          <Fold
            open={state.sameOpen}
            onToggle={() => store.set({ sameOpen: !state.sameOpen })}
            summary={`${countPairs(parts.same.length, files)} the same: ${countOf(Number(sameRows(run, parts.same)), "row")}`}
            label="Tables that are the same"
          >
            {parts.same.map((place) => (
              <QuietItem key={place} state={state} place={place} />
            ))}
          </Fold>
        )}
      </div>
      {held && !files.target && every.differ.length > 0 && (
        <DataBar frame={frame} store={store} state={state} movesSequences={movesSequences} />
      )}
      <ReportDialog
        {...reporting}
        store={store}
        state={state}
        files={files}
        onClose={() => setReporting((last) => ({ ...last, open: false }))}
      />
      {state.lost && (
        <section className="compare-bar" aria-label="Checked rows">
          <div className="compare-bar-body">
            <NotHeld onAgain={again} />
          </div>
        </section>
      )}
    </>
  );
}
