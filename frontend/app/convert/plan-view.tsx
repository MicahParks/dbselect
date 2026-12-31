import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/progress-bar/progress-bar.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faFilterSlash } from "@fortawesome/sharp-solid-svg-icons/faFilterSlash";
import { faFont } from "@fortawesome/sharp-solid-svg-icons/faFont";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { faRightLongToLine } from "@fortawesome/sharp-solid-svg-icons/faRightLongToLine";
import { faScaleBalanced } from "@fortawesome/sharp-solid-svg-icons/faScaleBalanced";
import { faSquare } from "@fortawesome/sharp-solid-svg-icons/faSquare";
import { faSquareCheck } from "@fortawesome/sharp-solid-svg-icons/faSquareCheck";
import { faTableRows } from "@fortawesome/sharp-solid-svg-icons/faTableRows";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router";

import { FilterField } from "~/compare/filter-field";
import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { downloadFile, fileNameOf } from "~/lib/download";
import { countOf, formatCount } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { useConfirmedWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";
import { LeftBehind, remaindersOf } from "./left-behind";
import { approximately, kindsOf, plural, toDecide, undecided } from "./model";
import type { Conversion, ConvertState } from "./store";
import { TableItem } from "./table-item";
import type { Names } from "./view";

/**
 * PlanView is a conversion before it writes: what the target will not get, the source's tables, each to convert
 * or not with its columns folded under it, and the button that reads their values and then converts them.
 */
export function PlanView({
  store,
  state,
  names,
}: {
  store: Conversion;
  state: ConvertState;
  names: Names;
}) {
  const { connection, store: tabs } = useWorkspace();
  const navigate = useNavigate();
  const confirmed = useConfirmedWrite();
  const { listed, plan, planning, unchecked, needle, checks, checking, edits, run } = state;
  const cta = useId();
  const sql = useId();
  const [sqlOpen, setSqlOpen] = useState(false);
  const scroll = useRef<HTMLDivElement>(null);

  const all = useMemo(() => listed ?? [], [listed]);
  const shown = useMemo(() => {
    const find = needle.trim().toLowerCase();
    return find === ""
      ? all
      : all.filter(
          (t) =>
            t.source.toLowerCase().includes(find) ||
            t.target.toLowerCase().includes(find) ||
            t.columns.some((c) => c.source.toLowerCase().includes(find)),
        );
  }, [all, needle]);
  const chosen = all.filter((t) => !unchecked.includes(t.source));
  const estimate = chosen.reduce((sum, t) => sum + Math.max(0, t.rows), 0);
  const remainders = useMemo(() => remaindersOf(plan), [plan]);
  const unread = chosen.filter((t) => !checks[t.source] || checks[t.source]!.error !== "");
  const refused = chosen.filter((t) => t.problems.length > 0).length;
  const columns = chosen.reduce(
    (sum, t) => sum + undecided(checks[t.source], edits[t.source]).length,
    0,
  );
  const decisions = chosen.reduce(
    (sum, t) => sum + toDecide(t, checks[t.source], edits[t.source]),
    0,
  );
  const filtered = needle.trim() !== "";
  const held = run.phase !== "idle";

  const check = (on: boolean) => {
    const turned = new Set(shown.map((t) => t.source));
    store.change({
      unchecked: on
        ? unchecked.filter((name) => !turned.has(name))
        : [...new Set([...unchecked, ...turned])],
    });
  };
  const checkFirst = unread.length > 0 || checking.going;
  // What stops the values being read stops the conversion too; the rest stops the conversion alone.
  const unready =
    chosen.length === 0
      ? "Check a table to convert it."
      : planning
        ? "The tables are being read again."
        : state.planError !== undefined
          ? "The plan could not be made."
          : "";
  const why =
    unready ||
    (checkFirst
      ? ""
      : plan?.reason
        ? plan.reason
        : refused > 0
          ? `${countOf(refused, "table")} cannot be made as planned: give ${refused === 1 ? "it" : "each"} another name, or leave ${refused === 1 ? "it" : "them"} out.`
          : columns > 0
            ? `Decide what becomes of ${countOf(columns, "column's values", "columns' values")}.`
            : "");
  const tables = countOf(chosen.length, "table");
  const leftText = kindsOf(remainders)
    .map((k) => plural(k.kind, k.items.length))
    .join(", ");
  const convert = () =>
    confirmed({
      title: `Convert ${tables} into ${names.target}`,
      confirmLabel: "Convert",
      lead: (
        <>
          This makes {tables} and fills {chosen.length === 1 ? "it" : "them"}. {names.source} is
          only read.{leftText !== "" && ` Left behind: ${leftText}.`}
        </>
      ),
      statements: plan?.script ? [plan.script] : [],
      run: () => store.convert(connection.confirmWrites),
    });

  /** decide shows the first thing to decide: its table's fold opened, and its field under the keyboard. */
  const decide = () => {
    const first = chosen.find((t) => toDecide(t, checks[t.source], edits[t.source]) > 0);
    if (!first) {
      return;
    }
    store.set({ needle: "", folds: [...new Set([...state.folds, first.source])] });
    setTimeout(() => {
      const row = scroll.current?.querySelector(`[data-table="${CSS.escape(first.source)}"]`);
      row?.scrollIntoView({ block: "nearest" });
      row?.querySelector<HTMLElement>("[data-undecided]")?.focus();
    }, 60);
  };
  const showLeft = () =>
    scroll.current?.querySelector(".convert-left")?.scrollIntoView({ block: "start" });
  const saveSql = () => {
    if (plan?.script) {
      downloadFile(
        `${fileNameOf(`convert ${names.source} to ${names.target}`, "convert")}.sql`,
        "application/sql",
        plan.script,
      );
    }
  };
  const openSql = () => {
    if (plan?.script) {
      void navigate(tabHref(connection.id, tabs.newQueryTab(plan.script)));
    }
  };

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
          onChange={(next) => store.set({ needle: next })}
        />
      ),
    },
    {
      id: "all",
      label: "Check all",
      icon: faSquareCheck,
      why: `Convert every table${filtered ? " shown" : ""}`,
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
      id: "reload",
      label: "Read the tables again",
      icon: faArrowsRotate,
      place: "more",
      why: "List the source's tables as they are now. Their values are checked again.",
      disabled: planning || checking.going,
      onSelect: () => store.list(),
    },
    {
      id: "names",
      label: "Names",
      icon: faFont,
      place: "more",
      choices: [
        {
          id: "own",
          label: `In ${names.targetEngine}'s own case`,
          checked: !state.exactNames,
          onSelect: () => store.change({ exactNames: false }),
        },
        {
          id: "exact",
          label: "Exactly as the source has them",
          checked: state.exactNames,
          onSelect: () => store.change({ exactNames: true }),
        },
      ],
    },
    {
      id: "after",
      label: "After converting",
      icon: faScaleBalanced,
      place: "more",
      choices: [
        {
          id: "compare",
          label: "Compare every row",
          checked: state.compareAfter,
          onSelect: () => store.set({ compareAfter: true }),
        },
        {
          id: "none",
          label: "Do not compare",
          checked: !state.compareAfter,
          onSelect: () => store.set({ compareAfter: false }),
        },
      ],
    },
  ];

  useCommands((): Command[] => [
    ...(checkFirst && !checking.going && why === ""
      ? [
          {
            id: "convert:check",
            group: "This conversion",
            label: "Check the values",
            detail: names.source,
            icon: faMagnifyingGlass,
            keywords: "read rows validate find",
            run: () => store.check(),
          },
        ]
      : []),
    ...(!checkFirst && why === ""
      ? [
          {
            id: "convert:run",
            group: "This conversion",
            label: `Convert ${tables}`,
            detail: `${names.source} → ${names.target}`,
            icon: faRightLongToLine,
            keywords: "migrate copy start run",
            run: convert,
          },
        ]
      : []),
    {
      id: "convert:all",
      group: "This conversion",
      label: "Check all tables",
      icon: faSquareCheck,
      keywords: "tick select include",
      run: () => check(true),
    },
    {
      id: "convert:none",
      group: "This conversion",
      label: "Check no table",
      icon: faSquare,
      keywords: "untick clear exclude",
      run: () => check(false),
    },
    {
      id: "convert:left",
      group: "This conversion",
      label: "Show what is left behind",
      icon: faTableRows,
      keywords: "triggers views functions lost",
      run: showLeft,
    },
  ]);

  const total = checking.names.length;
  return (
    <>
      <Toolbar
        label="Tables to convert"
        items={items}
        end={
          listed && (
            <span role="status">
              {chosen.length} of {all.length} checked
            </span>
          )
        }
      />
      {checking.going && (
        <div className="data-progress">
          <div className="tool-progress">
            <wa-progress-bar
              label="Checking the values"
              value={total === 0 ? 0 : (100 * checking.read) / total}
            ></wa-progress-bar>
            <span className="tool-progress-text" role="status">
              <span>
                {checking.read} of {countOf(total, "table")}
                {checking.table !== "" && (
                  <>
                    {" · "}reading <span className="mono">{checking.table}</span>
                    {checking.rows > 0n && `, ${countOf(Number(checking.rows), "row")}`}
                  </>
                )}
              </span>
            </span>
          </div>
          <wa-button size="s" appearance="outlined" onClick={() => store.stopChecking()}>
            Stop checking
          </wa-button>
        </div>
      )}
      <div ref={scroll} className="pane-scroll compare-scroll" tabIndex={-1}>
        {listed === undefined && state.planError === undefined ? (
          <div className="pane-state compare-reading">
            <Busy>Listing the tables of {names.source}…</Busy>
            <div className="compare-skeleton" aria-hidden="true">
              {Array.from({ length: 6 }, (_, i) => (
                <wa-skeleton key={i} effect="sheen"></wa-skeleton>
              ))}
            </div>
          </div>
        ) : listed === undefined ? (
          <ErrorCallout
            title="The tables could not be listed"
            error={state.planError}
            onRetry={() => store.list()}
            retrying={planning}
          />
        ) : all.length === 0 ? (
          <EmptyState icon={faTableRows} title="No table to convert">
            {names.source} has no table.
          </EmptyState>
        ) : (
          <>
            {state.planError !== undefined && (
              <ErrorCallout
                title="The plan could not be made"
                error={state.planError}
                onRetry={() => store.change({})}
                retrying={planning}
              />
            )}
            {plan?.reason && (
              <wa-callout variant="warning" role="status">
                <strong>This cannot be converted as it is planned.</strong> {plan.reason}
              </wa-callout>
            )}
            <LeftBehind
              remainders={remainders}
              notes={plan?.notes ?? []}
              none={chosen.length > 0}
            />
            <section className="data-part">
              <div className="section-head">
                <h2 className="eyebrow">Tables</h2>
                <span className="chip">{formatCount(all.length)}</span>
              </div>
              {shown.length === 0 ? (
                <EmptyState
                  icon={faFilterSlash}
                  title="No table matches"
                  actions={
                    <wa-button appearance="outlined" onClick={() => store.set({ needle: "" })}>
                      Clear the filter
                    </wa-button>
                  }
                >
                  None of the {countOf(all.length, "table")} names “{needle.trim()}”.
                </EmptyState>
              ) : (
                <ul className="diff-list" aria-label="Tables to convert">
                  {shown.map((table) => (
                    <TableItem
                      key={table.source}
                      table={table}
                      store={store}
                      state={state}
                      names={names}
                    />
                  ))}
                </ul>
              )}
            </section>
          </>
        )}
      </div>
      <section className="compare-bar" aria-label="What is converted">
        {sqlOpen && plan?.script && (
          <div id={sql} className="compare-bar-body convert-sql">
            <div className="convert-sql-head">
              <span className="eyebrow">What runs, but for the rows</span>
              <wa-copy-button value={plan.script} copy-label="Copy the SQL"></wa-copy-button>
              <wa-button size="s" appearance="plain" onClick={saveSql}>
                Save as SQL…
              </wa-button>
              <wa-button size="s" appearance="plain" onClick={openSql}>
                Open in the SQL editor
              </wa-button>
            </div>
            <SqlText
              text={plan.script}
              label="The conversion's SQL"
              className="compare-statements"
            />
          </div>
        )}
        <div className="compare-strip">
          <strong className="compare-count">
            {chosen.length === 0 ? "No table checked" : `${tables} to convert`}
          </strong>
          {chosen.length > 0 && estimate > 0 && (
            <span className="compare-why">{approximately(estimate)}</span>
          )}
          {decisions > 0 && (
            <button type="button" className="chip chip-highlight chip-button" onClick={decide}>
              {decisions} to decide
            </button>
          )}
          {remainders.length > 0 && (
            <button type="button" className="chip chip-warning chip-button" onClick={showLeft}>
              {remainders.length} left behind
            </button>
          )}
          {plan?.script && (
            <wa-button
              size="s"
              appearance="plain"
              aria-expanded={sqlOpen}
              aria-controls={sqlOpen ? sql : undefined}
              onClick={() => setSqlOpen(!sqlOpen)}
            >
              <span slot="start">
                <FontAwesomeIcon icon={sqlOpen ? faChevronDown : faChevronRight} />
              </span>
              SQL
            </wa-button>
          )}
          <span className="compare-space"></span>
          <span className="wa-visually-hidden" role="status">
            {state.said}
            {state.said !== "" && decisions > 0 ? ` ${decisions} to decide.` : ""}
          </span>
          {why !== "" && chosen.length > 0 && !planning && (
            <span className="compare-why convert-why">{why}</span>
          )}
          {held && (
            <wa-button
              size="s"
              appearance="outlined"
              onClick={() => store.set({ view: run.done && !run.done.canceled ? "proof" : "run" })}
            >
              Back to the run
            </wa-button>
          )}
          {checkFirst ? (
            <wa-button
              id={cta}
              size="s"
              variant="brand"
              className="cta"
              disabled={why !== "" || checking.going}
              loading={checking.going}
              onClick={() => store.check()}
            >
              <span slot="start">
                <FontAwesomeIcon icon={faMagnifyingGlass} />
              </span>
              Check the values
            </wa-button>
          ) : (
            <wa-button
              id={cta}
              size="s"
              variant="brand"
              className="cta"
              disabled={why !== ""}
              onClick={convert}
            >
              <span slot="start">
                <FontAwesomeIcon icon={faRightLongToLine} />
              </span>
              Convert {chosen.length === 0 ? "tables" : tables}
            </wa-button>
          )}
          <wa-tooltip for={cta}>
            {why ||
              (checkFirst
                ? `Read every row of the ${tables} in ${names.source} to find what ${names.target} cannot hold. Nothing is written.`
                : `Make ${chosen.length === 1 ? "it" : "them"} in ${names.target} and copy ${chosen.length === 1 ? "its" : "their"} rows.`)}
          </wa-tooltip>
        </div>
      </section>
    </>
  );
}
