import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faArrowRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRight";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId } from "react";

import {
  ConversionIssue,
  type ConversionColumn,
  type ConversionFinding,
  type ConversionTable,
} from "~/gen/dbselect/v1/convert_pb";
import { typed } from "~/lib/events";
import {
  answerOf,
  approximately,
  choiceOf,
  editedColumn,
  findingText,
  keyed,
  optionsOf,
  toDecide,
  type Answer,
  type ColumnEdit,
  type TableEdit,
} from "./model";
import { madeIn, type Conversion, type ConvertState } from "./store";
import type { Names } from "./view";

interface Props {
  table: ConversionTable;
  store: Conversion;
  state: ConvertState;
  names: Names;
}

/**
 * Finding is what a column's values, or a key's rows, say of the plan: what the target does not hold, and where
 * there is a choice, what becomes of them.
 */
function Finding({
  finding,
  type,
  edit,
  names,
  onAnswer,
  onLeaveOut,
}: {
  finding: ConversionFinding;
  type: string;
  edit: TableEdit | undefined;
  names: Names;
  onAnswer: (answer: Answer) => void;
  onLeaveOut: () => void;
}) {
  const options = optionsOf(finding);
  const answer = answerOf(edit, finding);
  const waits = finding.blocking && answer === undefined;
  const text = findingText(finding, type, names.targetEngine);
  return (
    <li className="convert-finding">
      <span
        className={
          waits ? "chip chip-highlight" : answer !== undefined ? "chip" : "chip chip-warning"
        }
      >
        {waits
          ? "to decide"
          : answer !== undefined
            ? "decided"
            : keyed(finding)
              ? "left behind"
              : "changes"}
      </span>
      <span>
        {text}
        {keyed(finding) &&
          (finding.blocking
            ? ` ${names.targetEngine} cannot take the table with them.`
            : " The key will be left behind.")}
      </span>
      {options.length > 0 ? (
        <wa-select
          // The select keeps the label of the option it first showed.
          key={answer ?? ""}
          size="s"
          className="inline-label convert-answer"
          placeholder="Choose"
          value={answer ?? ""}
          data-undecided={waits ? "" : undefined}
          onInput={(e) => {
            const next = String((e.target as WaSelect).value ?? "") as Answer | "";
            if (next !== "" && next !== answer) {
              onAnswer(next);
            }
          }}
        >
          <span slot="label">
            What becomes of them
            <span className="wa-visually-hidden"> in {finding.column || finding.name}</span>
          </span>
          {options.map((option) => (
            <wa-option key={option.answer} value={option.answer}>
              {option.label}
            </wa-option>
          ))}
        </wa-select>
      ) : (
        finding.blocking && (
          <wa-button
            size="s"
            appearance="outlined"
            data-undecided={waits ? "" : undefined}
            onClick={onLeaveOut}
          >
            Leave this table out
          </wa-button>
        )
      )}
    </li>
  );
}

/** Column is one column of a table's plan: whether it is converted, its name and type in the target, and its values. */
function Column({
  column,
  findings,
  table,
  store,
  state,
  names,
}: Props & { column: ConversionColumn; findings: ConversionFinding[] }) {
  const edit = state.edits[table.source];
  const mine = edit?.columns?.[column.source];
  const off = column.reason !== "" && !column.leftOut;
  const yours = mine?.type !== undefined && mine.type !== "" && mine.type !== column.suggestedType;
  /** change takes a choice of this column's. One that changes what its values must fit forgets their check. */
  const change = (next: ColumnEdit, values = false) =>
    store.change({
      edits: editedColumn(state.edits, table.source, column.source, next),
      ...(values ? { checks: store.unchecking(table.source) } : {}),
    });
  const answer = (finding: ConversionFinding, next: Answer) => {
    if (next === "type") {
      change({ type: finding.type }, true);
      return;
    }
    if (next === "nullable") {
      change({ nullable: true });
      return;
    }
    const choice = choiceOf(next);
    if (choice !== undefined) {
      change({
        ...(finding.issue === ConversionIssue.NULL ? { nullable: false } : {}),
        answers: { ...mine?.answers, [finding.issue]: choice },
      });
    }
  };
  return (
    <li className="convert-column" data-off={column.leftOut || off ? "true" : undefined}>
      <div className="convert-from">
        <wa-checkbox
          size="s"
          checked={!column.leftOut && !off && !mine?.leftOut}
          disabled={off}
          onInput={(e) => change({ leftOut: !(e.target as WaCheckbox).checked }, true)}
        >
          <span className="wa-visually-hidden">Convert </span>
          <span className="mono">{column.source}</span>
        </wa-checkbox>
        <span className="pair-type mono">{column.sourceType}</span>
        {column.key && <span className="chip chip-quiet">key</span>}
        {column.identity && <span className="chip chip-quiet">numbered</span>}
      </div>
      {!off && !column.leftOut && (
        <div className="convert-to">
          <FontAwesomeIcon icon={faArrowRight} className="convert-arrow" aria-hidden="true" />
          <wa-input
            size="s"
            className="mono-value label-hidden convert-name"
            label={`Name of ${column.source} in ${names.targetEngine}`}
            autocomplete="off"
            spellcheck={false}
            value={mine?.target ?? column.target}
            onInput={(e) => change({ target: typed(e) })}
          ></wa-input>
          <wa-input
            size="s"
            className="mono-value label-hidden convert-type"
            label={`Type of ${column.source} in ${names.targetEngine}`}
            autocomplete="off"
            spellcheck={false}
            value={mine?.type ?? column.type}
            onInput={(e) => change({ type: typed(e) }, true)}
          ></wa-input>
          {yours && (
            <>
              <span className="chip">yours</span>
              <wa-button size="s" appearance="plain" onClick={() => change({ type: "" }, true)}>
                Back to {column.suggestedType}
              </wa-button>
            </>
          )}
        </div>
      )}
      {(off || column.notes.length > 0 || findings.length > 0) && (
        <ul className="data-notes convert-column-notes">
          {off && (
            <li>
              <span className="chip chip-warning">left behind</span>
              <span>{column.reason}</span>
            </li>
          )}
          {column.notes.map((note) => (
            <li key={note}>
              <span className="chip chip-warning">changes</span>
              <span>{note}</span>
            </li>
          ))}
          {findings.map((finding) => (
            <Finding
              key={finding.issue}
              finding={finding}
              type={column.type}
              edit={edit}
              names={names}
              onAnswer={(next) => answer(finding, next)}
              onLeaveOut={() => store.change({ unchecked: [...state.unchecked, table.source] })}
            />
          ))}
        </ul>
      )}
    </li>
  );
}

/** TableFold is a table's plan: its name in the target, what stops it, its columns, and the rows it copies. */
function TableFold({ id, table, store, state, names }: Props & { id: string }) {
  const edit = state.edits[table.source];
  const check = state.checks[table.source];
  const findings = check?.findings ?? [];
  const leaveOut = () => store.change({ unchecked: [...state.unchecked, table.source] });
  const set = (next: TableEdit, values = false) =>
    store.change({
      edits: { ...state.edits, [table.source]: { ...edit, ...next } },
      ...(values ? { checks: store.unchecking(table.source) } : {}),
    });
  const ofKeys = findings.filter((f) => keyed(f) || f.column === "");
  return (
    <div id={id} className="pair-fold enter" role="group" aria-label={`Plan of ${table.source}`}>
      <div className="convert-target">
        <wa-input
          size="s"
          label="Target table"
          className="mono-value inline-label pair-select"
          autocomplete="off"
          spellcheck={false}
          value={edit?.target ?? table.target}
          data-undecided={table.problems.length > 0 ? "" : undefined}
          onInput={(e) => set({ target: typed(e) })}
        ></wa-input>
        {table.problems.length > 0 && (
          <wa-button size="s" appearance="outlined" onClick={leaveOut}>
            Leave this table out
          </wa-button>
        )}
      </div>
      {table.problems.map((problem) => (
        <p key={problem} className="field-error">
          {problem}
        </p>
      ))}
      {ofKeys.length > 0 && (
        <ul className="data-notes convert-column-notes" aria-label={`Keys of ${table.source}`}>
          {ofKeys.map((finding) => (
            <Finding
              key={`${finding.issue} ${finding.name}`}
              finding={finding}
              type=""
              edit={edit}
              names={names}
              onAnswer={(next) => {
                const choice = choiceOf(next);
                if (choice !== undefined && finding.column !== "") {
                  const now = edit?.columns?.[finding.column]?.answers;
                  store.change({
                    edits: editedColumn(state.edits, table.source, finding.column, {
                      answers: { ...now, [finding.issue]: choice },
                    }),
                  });
                }
              }}
              onLeaveOut={leaveOut}
            />
          ))}
        </ul>
      )}
      <div className="pair-part">
        <h3 className="eyebrow">Columns</h3>
        <ul className="convert-columns" aria-label={`Columns of ${table.source}`}>
          {table.columns.map((column) => (
            <Column
              key={column.source}
              column={column}
              findings={findings.filter((f) => f.column === column.source && !keyed(f))}
              table={table}
              store={store}
              state={state}
              names={names}
            />
          ))}
        </ul>
      </div>
      {table.leftBehind.length > 0 && (
        <ul
          className="data-notes convert-column-notes"
          aria-label={`Left behind of ${table.source}`}
        >
          {table.leftBehind.map((r, i) => (
            <li key={i}>
              <span className="chip chip-warning">left behind</span>
              <span>
                The {r.kind} <span className="mono">{r.name}</span>
                {r.reason !== "" && `: ${r.reason}`}
              </span>
            </li>
          ))}
        </ul>
      )}
      <wa-input
        size="s"
        label="Source rows where"
        className="mono-value"
        placeholder="created_at >= '2026-01-01'"
        autocomplete="off"
        spellcheck={false}
        hint="Only these rows are copied and compared."
        value={edit?.where ?? ""}
        onInput={(e) => set({ where: typed(e) }, true)}
      ></wa-input>
    </div>
  );
}

/**
 * TableItem is one of the source's tables before a conversion: its box, its name in the target, its rows, what
 * its values said, and what is to decide of it. Its plan is folded under it.
 */
export function TableItem({ table, store, state, names }: Props) {
  const fold = useId();
  const { checks, checking, unchecked, edits, folds } = state;
  const included = !unchecked.includes(table.source);
  const open = folds.includes(table.source);
  const check = checks[table.source];
  const reading = checking.going && checking.names.includes(table.source) && !check;
  const decisions = included ? toDecide(table, check, edits[table.source]) : 0;
  const rows = approximately(table.rows);
  const converted = madeIn(state.run).includes(table.source);
  const toggle = () =>
    store.set({
      folds: open ? folds.filter((f) => f !== table.source) : [...folds, table.source],
    });
  return (
    <li className="diff-group" data-table={table.source}>
      <div className="diff pair" data-off={included ? undefined : "true"}>
        <wa-checkbox
          size="s"
          checked={included}
          onInput={(e) =>
            store.change({
              unchecked: (e.target as WaCheckbox).checked
                ? unchecked.filter((name) => name !== table.source)
                : [...unchecked, table.source],
            })
          }
        >
          <span className="diff-name">
            <span className="wa-visually-hidden">Convert </span>
            <span className="diff-object mono">{table.source}</span>
            {table.target !== table.source && (
              <>
                <FontAwesomeIcon icon={faArrowRight} className="convert-arrow" aria-label="to" />
                <span className="diff-object mono">{table.target}</span>
              </>
            )}
          </span>
        </wa-checkbox>
        {rows !== "" && <span className="diff-text text-quiet pair-rows">{rows}</span>}
        {included &&
          (reading ? (
            <span className="chip chip-quiet">
              {checking.table === table.source ? "reading…" : "waiting"}
            </span>
          ) : check && check.error === "" ? (
            <span className="chip chip-quiet">checked</span>
          ) : (
            <span className="chip chip-quiet">values not checked</span>
          ))}
        {converted && <span className="chip chip-success">converted</span>}
        {decisions > 0 && <span className="chip chip-highlight">{decisions} to decide</span>}
        {table.leftBehind.length > 0 && (
          <span className="chip chip-warning">{table.leftBehind.length} left behind</span>
        )}
        <wa-button
          size="s"
          appearance="plain"
          className="diff-more"
          aria-expanded={open}
          aria-controls={open ? fold : undefined}
          onClick={toggle}
        >
          <span slot="start">
            <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
          </span>
          Show columns
          <span className="wa-visually-hidden"> of {table.source}</span>
        </wa-button>
        {included && table.problems.length > 0 && (
          <ul className="data-notes">
            {table.problems.map((problem) => (
              <li key={problem}>
                <span className="chip chip-highlight">to decide</span>
                <span>{problem}</span>
              </li>
            ))}
          </ul>
        )}
        {included && check && check.error !== "" && (
          <div className="table-failure">
            <span className="mono error-callout-message">{check.error}</span>
            <wa-button
              size="s"
              appearance="outlined"
              disabled={checking.going || state.planning}
              onClick={() => store.check(table.source)}
            >
              Check again
            </wa-button>
          </div>
        )}
      </div>
      {open && <TableFold id={fold} table={table} store={store} state={state} names={names} />}
    </li>
  );
}
