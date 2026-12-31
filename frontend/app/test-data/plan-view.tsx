import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/progress-bar/progress-bar.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faArrowRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowRotateLeft";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faDice } from "@fortawesome/sharp-solid-svg-icons/faDice";
import { faEye } from "@fortawesome/sharp-solid-svg-icons/faEye";
import { faFileCode } from "@fortawesome/sharp-solid-svg-icons/faFileCode";
import { faFlaskVial } from "@fortawesome/sharp-solid-svg-icons/faFlaskVial";
import { faHashtag } from "@fortawesome/sharp-solid-svg-icons/faHashtag";
import { faSquare } from "@fortawesome/sharp-solid-svg-icons/faSquare";
import { faSquareCheck } from "@fortawesome/sharp-solid-svg-icons/faSquareCheck";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";

import { FilterField } from "~/compare/filter-field";
import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { Busy, Elapsed, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import type { TestDataGeneratorInfo } from "~/gen/dbselect/v1/test_data_pb";
import { typed } from "~/lib/events";
import { countOf, formatCount } from "~/lib/text";
import {
  blocked,
  blockedWhy,
  guessed,
  MANY,
  newSeed,
  roughly,
  shownOf,
  totalOf,
  withChecked,
  withRows,
  yours,
} from "./model";
import { fileOf } from "./save-dialog";
import type { TestData, TestDataState } from "./store";
import { TableItem } from "./table-item";

const COUNTS = [10, 100, 1000, 10_000, 100_000];

/** Focus is a place of the plan the keyboard goes to, once it is drawn. */
interface Focus {
  table: string;
  /** column is empty for the table's count. */
  column: string;
}

/**
 * PlanView is a schema's test data before any of it is written: its tables, each to fill or not and with how many
 * rows, their columns folded under them, and the button that fills them.
 */
export function PlanView({
  store,
  state,
  schema,
  generators,
  goTo,
  onSave,
}: {
  store: TestData;
  state: TestDataState;
  schema: string;
  generators: readonly TestDataGeneratorInfo[];
  /** goTo is a column a refused fill named, shown as the plan opens. */
  goTo: Focus | undefined;
  onSave: () => void;
}) {
  const { recipe, plan, planning, needle, look, saving, run } = state;
  const cta = useId();
  const seed = useId();
  const scroll = useRef<HTMLDivElement>(null);
  const [dropping, setDropping] = useState(false);
  const tables = useMemo(() => plan?.tables ?? [], [plan]);
  const shown = useMemo(
    () => shownOf(tables, recipe, needle, look),
    [tables, recipe, needle, look],
  );
  const able = tables.filter((t) => t.refusal === "").map((t) => t.name);
  const total = totalOf(plan);
  const wrong = useMemo(() => blocked(plan), [plan]);
  const unread = tables.filter((t) => t.filled && t.unreadChecks.length > 0);
  const checks = unread.reduce((sum, t) => sum + t.unreadChecks.length, 0);
  const mine = yours(recipe);
  const none = !tables.some((t) => recipe.tables[t.name] && !recipe.tables[t.name]!.leftOut);
  const words = countOf(total.tables, "table");
  const why = none
    ? "Check a table to fill it."
    : saving
      ? "The SQL is being written."
      : planning
        ? "The samples are being made."
        : state.planError !== undefined
          ? "The plan could not be made."
          : wrong.length > 0
            ? blockedWhy(wrong)
            : "";

  /** reveal opens a table's fold, and puts the keyboard on a column's generator, or on the table's count. */
  const reveal = useCallback(
    ({ table, column }: Focus) => {
      store.set({ needle: "", found: [], look: false });
      store.unfold({ folds: [...new Set([...store.snapshot().folds, table])] });
      setTimeout(() => {
        const row = scroll.current?.querySelector(`[data-table="${CSS.escape(table)}"]`);
        const field = row?.querySelector<HTMLElement>(
          column === "" ? ".gen-count" : `[data-column="${CSS.escape(column)}"] wa-combobox`,
        );
        (field ?? row)?.scrollIntoView({ block: "nearest" });
        field?.focus();
      }, 60);
    },
    [store],
  );
  useEffect(() => {
    if (goTo) {
      reveal(goTo);
    }
  }, [goTo, reveal]);

  // The table it was opened from may stand far down the list.
  const first = plan === undefined ? "" : state.goTo;
  useEffect(() => {
    if (first !== "") {
      scroll.current
        ?.querySelector(`[data-table="${CSS.escape(first)}"]`)
        ?.scrollIntoView({ block: "start" });
      store.set({ goTo: "" });
    }
  }, [first, store]);

  const check = (on: boolean) =>
    store.edit(
      withChecked(
        recipe,
        shown.flatMap(({ table }) => (on && !able.includes(table.name) ? [] : [table.name])),
        on,
      ),
      { said: on ? "Every table shown is checked." : "No table shown is checked.", redrawn: "all" },
    );
  const draw = (next: string) => store.edit({ ...recipe, seed: next }, { redrawn: "all" });
  const find = (next: string) =>
    store.find(
      next,
      shownOf(tables, recipe, next, look).flatMap((s) => (s.found ? [s.table.name] : [])),
    );
  const lookOnly = () => {
    const next = !look;
    store.unfold({
      look: next,
      ...(next
        ? {
            folds: [
              ...new Set([
                ...state.folds,
                ...shownOf(tables, recipe, needle, true)
                  .filter((s) => s.columns.length > 0)
                  .map((s) => s.table.name),
              ]),
            ],
          }
        : {}),
    });
  };

  const filtered = needle.trim() !== "" || look;
  const items: ToolbarItem[] = [
    {
      id: "filter",
      grow: true,
      basis: 9,
      slot: (
        <FilterField
          label="Filter the tables"
          placeholder="Filter by table or column…"
          value={needle}
          onChange={find}
        />
      ),
    },
    {
      id: "all",
      label: "Check all",
      icon: faSquareCheck,
      why: `Fill every table${filtered ? " shown" : ""}`,
      onSelect: () => check(true),
    },
    {
      id: "none",
      label: "Check none",
      icon: faSquare,
      why: filtered ? "Untick every table shown" : "Untick every table",
      onSelect: () => check(false),
    },
    {
      id: "rows",
      label: "Rows for all",
      icon: faHashtag,
      why: "Sets the count of every checked table. A table counted by its parent keeps its ratio.",
      disabled: none,
      choices: COUNTS.map((rows) => ({
        id: String(rows),
        label: `${formatCount(rows)} each`,
        onSelect: () =>
          store.edit(withRows(recipe, rows), { said: `${formatCount(rows)} rows each.` }),
      })),
    },
    {
      id: "look",
      label: "Only what needs a look",
      icon: faEye,
      place: "more",
      checked: look,
      why: "What can't be filled, holds a check that was not read, or was changed by hand",
      onSelect: lookOnly,
    },
    {
      id: "reload",
      label: "Read the tables again",
      icon: faArrowsRotate,
      place: "more",
      disabled: planning,
      why: "Read the schema and its tables' counts as they are now",
      onSelect: () => store.reload(),
    },
    {
      id: "guesses",
      label: "Back to the guesses…",
      icon: faArrowRotateLeft,
      place: "more",
      disabled: mine === 0,
      why: mine === 0 ? "No column was changed" : "Drop every change made to a column",
      onSelect: () => setDropping(true),
    },
  ];

  useCommands((): Command[] => {
    const group = "This test data";
    return [
      ...(why === ""
        ? [
            {
              id: "test-data:fill",
              group,
              label: `Fill ${words}…`,
              icon: faFlaskVial,
              keywords: "run start insert add rows",
              run: () => store.question(),
            },
            {
              id: "test-data:save",
              group,
              label: "Save as SQL…",
              icon: faFileCode,
              keywords: "insert script file export",
              run: onSave,
            },
          ]
        : []),
      {
        id: "test-data:all",
        group,
        label: "Check all tables",
        icon: faSquareCheck,
        keywords: "tick select include",
        run: () => check(true),
      },
      {
        id: "test-data:none",
        group,
        label: "Check no table",
        icon: faSquare,
        keywords: "untick clear exclude",
        run: () => check(false),
      },
      {
        id: "test-data:seed",
        group,
        label: "New seed",
        icon: faDice,
        keywords: "random again other values",
        run: () => draw(newSeed()),
      },
      ...(wrong[0]
        ? [
            {
              id: "test-data:wrong",
              group,
              label: "Show what can't be filled",
              icon: faTriangleExclamation,
              keywords: "problem error column",
              run: () => reveal(wrong[0]!),
            },
          ]
        : []),
    ];
  });

  if (plan === undefined) {
    return state.planError === undefined ? (
      <div className="pane-state compare-reading">
        <Busy>Reading the tables of {schema}…</Busy>
        <div className="compare-skeleton" aria-hidden="true">
          {Array.from({ length: 6 }, (_, i) => (
            <wa-skeleton key={i} effect="sheen"></wa-skeleton>
          ))}
        </div>
      </div>
    ) : (
      <div className="pane-scroll compare-scroll">
        <ErrorCallout
          title="The tables could not be read"
          error={state.planError}
          onRetry={() => store.reload()}
          retrying={planning}
        />
      </div>
    );
  }
  if (tables.length === 0) {
    return (
      <div className="pane-state">
        <EmptyState icon={faFlaskVial} title="No table to fill">
          {schema} has no table yet.
        </EmptyState>
      </div>
    );
  }

  const writing = saving && plan.order[saving.table];
  const place = tables.find((t) => t.name === writing);
  return (
    <>
      <Toolbar label="Tables to fill" items={items} />
      {saving && (
        <div className="data-progress">
          <div className="tool-progress">
            <wa-progress-bar
              label={`Writing ${fileOf(saving.path)}`}
              value={
                (100 *
                  (saving.table + (place ? saving.rows / Math.max(1, Number(place.rows)) : 0))) /
                Math.max(1, plan.order.length)
              }
            ></wa-progress-bar>
            <span className="tool-progress-text" role="status">
              <span>
                Writing <span className="mono">{fileOf(saving.path)}</span>: table{" "}
                {formatCount(saving.table + 1)} of {formatCount(plan.order.length)}
              </span>
              <Elapsed />
            </span>
          </div>
          <wa-button size="s" appearance="outlined" onClick={() => store.stopSaving()}>
            Stop saving
          </wa-button>
        </div>
      )}
      <div ref={scroll} className="pane-scroll compare-scroll" tabIndex={-1}>
        {state.planError !== undefined && (
          <ErrorCallout
            title="The plan could not be made"
            error={state.planError}
            onRetry={() => store.reload()}
            retrying={planning}
          />
        )}
        {state.changed && (
          <wa-callout variant="warning" role="status">
            <span slot="icon">
              <FontAwesomeIcon icon={faTriangleExclamation} />
            </span>
            {schema} changed in the database.{" "}
            {[
              state.changed.gone > 0 &&
                `${countOf(state.changed.gone, "column")} of your plan ${state.changed.gone === 1 ? "is" : "are"} gone.`,
              state.changed.added > 0 &&
                `${countOf(state.changed.added, "column")} ${state.changed.added === 1 ? "is new, with a guess." : "are new, each with a guess."}`,
            ]
              .filter(Boolean)
              .join(" ")}
            <div className="form-actions">
              <wa-button
                size="s"
                appearance="outlined"
                onClick={() => store.set({ changed: undefined })}
              >
                Dismiss
              </wa-button>
            </div>
          </wa-callout>
        )}
        {shown.length === 0 ? (
          <div className="form-actions">
            <p className="stage-note">
              {needle.trim() === ""
                ? "Nothing here needs a look."
                : `No table or column matches ${needle.trim()}.`}
            </p>
            <wa-button
              size="s"
              appearance="plain"
              onClick={() => store.set({ needle: "", found: [], look: false })}
            >
              Clear the filter
            </wa-button>
          </div>
        ) : (
          <ul className="diff-list" aria-label="Tables to fill">
            {shown.map((s) => (
              <TableItem
                key={s.table.name}
                shown={s}
                store={store}
                state={state}
                generators={generators}
                schema={schema}
                onReveal={(table, column) => reveal({ table, column })}
              />
            ))}
          </ul>
        )}
      </div>
      {total.rows > MANY && (
        <p className="pane-note gen-many">
          {roughly(total.rows)} rows go in one transaction: the database's log grows with it, and
          the new rows stay locked until it ends.
        </p>
      )}
      <section className="compare-bar" aria-label="What is filled">
        <div className="compare-strip">
          <strong className="compare-count">
            {none ? "No table checked" : `${words}, ${countOf(total.rows, "row")}`}
          </strong>
          {wrong.length > 0 && (
            <button
              type="button"
              className="chip chip-danger chip-button"
              onClick={() => reveal(wrong[0]!)}
            >
              {formatCount(wrong.length)} can't be filled
            </button>
          )}
          {checks > 0 && (
            <button
              type="button"
              className="chip chip-warning chip-button"
              onClick={() => reveal({ table: unread[0]!.name, column: "" })}
            >
              {countOf(checks, "check")} not read
            </button>
          )}
          <span className="wa-visually-hidden" role="status">
            {state.said}
            {!planning && wrong.length > 0 && ` ${blockedWhy(wrong)}`}
          </span>
          <span className="compare-space"></span>
          {why !== "" && <span className="compare-why convert-why">{why}</span>}
          <div className="gen-seed">
            <wa-input
              id={seed}
              size="s"
              label="Seed"
              className="mono-value inline-label"
              autocomplete="off"
              spellcheck={false}
              value={recipe.seed}
              onInput={(e) => {
                const next = typed(e).trim();
                if (next !== "" && next !== recipe.seed) {
                  draw(next);
                }
              }}
            ></wa-input>
            <wa-tooltip for={seed}>The same seed and plan give the same rows again.</wa-tooltip>
            <wa-button size="s" appearance="plain" onClick={() => draw(newSeed())}>
              <span slot="start">
                <FontAwesomeIcon icon={faDice} />
              </span>
              New seed
            </wa-button>
          </div>
          <wa-button size="s" appearance="outlined" disabled={why !== ""} onClick={onSave}>
            Save as SQL…
          </wa-button>
          <wa-button
            id={cta}
            size="s"
            variant="brand"
            className="cta"
            disabled={why !== ""}
            onClick={() => store.question()}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faFlaskVial} />
            </span>
            Fill {none ? "tables" : words}…
          </wa-button>
          <wa-tooltip for={cta}>
            {why || "Shows what is added and where, and asks before anything is written."}
          </wa-tooltip>
        </div>
      </section>
      <ConfirmDialog
        open={dropping}
        title={`Drop your ${countOf(mine, "change")}?`}
        confirmLabel="Drop them"
        cancelLabel="Keep them"
        onConfirm={() => {
          setDropping(false);
          store.edit(guessed(recipe), { said: "Every column is guessed again.", redrawn: "all" });
        }}
        onCancel={() => setDropping(false)}
      >
        <p style={{ margin: 0 }}>
          Every column goes back to the generator dbSelect guessed. The seed stays
          {run.phase === "idle" ? "" : ", and so does what was filled"}.
        </p>
      </ConfirmDialog>
    </>
  );
}
