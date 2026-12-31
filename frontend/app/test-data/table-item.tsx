import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faBolt } from "@fortawesome/sharp-solid-svg-icons/faBolt";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId } from "react";

import type {
  TestDataGeneratorInfo,
  TestDataParent,
  TestDataTable,
} from "~/gen/dbselect/v1/test_data_pb";
import { countOf, formatCount, listOf } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { CellText, ColumnItem, isDefault, Ways } from "./column-item";
import { CountField } from "./count-field";
import {
  blockedIn,
  isChecked,
  perText,
  ROWS,
  waysOn,
  withChecked,
  withTable,
  yoursIn,
  type PerParent,
  type Shown,
} from "./model";
import { type TestData, type TestDataState } from "./store";

interface Props {
  shown: Shown;
  store: TestData;
  state: TestDataState;
  generators: readonly TestDataGeneratorInfo[];
  /** schema is the one filled, whose tables a plan may add. */
  schema: string;
  /** onReveal opens a table's fold and puts the keyboard on a column of it. */
  onReveal: (table: string, column: string) => void;
}

/** heldText is how many rows a table holds, an estimate marked as one, and heldRows says it with its noun. */
export function heldText(table: { heldRows: bigint; heldEstimated: boolean }): string {
  return `${table.heldEstimated ? "~" : ""}${formatCount(table.heldRows)}`;
}

function heldRows(table: { heldRows: bigint; heldEstimated: boolean }): string {
  return `${heldText(table)} ${table.heldRows === 1n ? "row" : "rows"}`;
}

/** Counted is how a table's rows are counted: as a number, or so many for each row of a table it points at. */
function Counted({ shown, store, state }: Pick<Props, "shown" | "store" | "state">) {
  const { table } = shown;
  const { recipe } = state;
  const edit = recipe.tables[table.name];
  const per = edit?.perParent;
  const parents = table.parents.filter((p) => p.table !== table.name);
  if (parents.length === 0) {
    return null;
  }
  const parent = parents.find((p) => p.foreignKey === per?.foreignKey);
  const count = (perParent: PerParent | undefined) =>
    store.edit(withTable(recipe, table.name, { perParent }), {
      redrawn: table.columns.map((c) => JSON.stringify([table.name, c.name])),
    });
  // Two keys to one parent are told apart by their columns.
  const nameOf = (p: TestDataParent) =>
    parents.filter((other) => other.table === p.table).length > 1
      ? `${p.table}, by ${p.columns.join(" and ")}`
      : p.table;
  return (
    <div className="pair-source">
      <wa-select
        key={per?.foreignKey ?? ""}
        size="s"
        className="inline-label gen-counted"
        value={parent ? String(parents.indexOf(parent)) : "number"}
        onInput={(e) => {
          const next = String((e.target as WaSelect).value ?? "number");
          const picked = parents[Number(next)];
          if (picked?.foreignKey !== per?.foreignKey) {
            count(picked && { foreignKey: picked.foreignKey, from: 0, to: 10 });
          }
        }}
      >
        <span slot="label">
          Rows are counted<span className="wa-visually-hidden"> in {table.name}</span>
        </span>
        <wa-option value="number">As a number</wa-option>
        {parents.map((p, place) => (
          <wa-option key={p.foreignKey} value={String(place)}>
            For each row of {nameOf(p)}
          </wa-option>
        ))}
      </wa-select>
      {per && parent && (
        <>
          <CountField
            label="From"
            of={`rows for each row of ${parent.table}`}
            className="gen-short"
            value={per.from}
            max={per.to}
            onCount={(from) => count({ ...per, from })}
          />
          <CountField
            label="to"
            of={`rows for each row of ${parent.table}`}
            className="gen-short"
            value={per.to}
            min={Math.max(1, per.from)}
            max={1_000_000}
            onCount={(to) => count({ ...per, to })}
          />
          <span className="stage-note">
            Each {parent.table} row gets{" "}
            {per.from === per.to
              ? formatCount(per.from)
              : `between ${formatCount(per.from)} and ${formatCount(per.to)}`}{" "}
            {table.name} rows.
          </span>
        </>
      )}
    </div>
  );
}

/** Meets is what a fill of a table will meet: rows, triggers, checks it cannot read, parents that are not filled. */
function Meets({
  shown,
  store,
  state,
  schema,
}: Pick<Props, "shown" | "store" | "state" | "schema">) {
  const { table } = shown;
  const { recipe } = state;
  // A table that points at itself is filled as it is.
  const out = table.parents.filter((p) => !p.filled && p.heldRows > 0n && p.table !== table.name);
  if (
    table.heldRows === 0n &&
    table.triggers.length + table.unreadChecks.length + out.length + table.notes.length === 0
  ) {
    return null;
  }
  return (
    <ul className="data-notes gen-notes" aria-label={`What a fill of ${table.name} meets`}>
      {table.heldRows > 0n && (
        <li>
          <span className="chip">holds rows</span>
          <span>
            Its {heldRows(table)} {table.heldRows === 1n ? "stays" : "stay"}. Keys go on from the
            highest value there, and unique values miss those there.
          </span>
        </li>
      )}
      {table.triggers.length > 0 && (
        <li>
          <span className="chip">
            <FontAwesomeIcon icon={faBolt} />
            {countOf(table.triggers.length, "trigger")}
          </span>
          <span>
            <span className="mono">{listOf(table.triggers)}</span>{" "}
            {table.triggers.length === 1 ? "fires" : "fire"} for every row added: dbSelect never
            disables a trigger.
          </span>
        </li>
      )}
      {table.unreadChecks.map((check) => (
        <li key={check}>
          <span className="chip chip-warning">check not read</span>
          <span>dbSelect can't read this check, so the fill shows whether the rows pass it.</span>
          <SqlText text={check} label={`A check of ${table.name}`} className="gen-check" />
        </li>
      ))}
      {out.map((parent) => (
        <li key={parent.foreignKey}>
          <span className="chip chip-warning">parent left out</span>
          <span>
            {parent.schema === schema ? parent.table : `${parent.schema}.${parent.table}`} is not in
            the plan, so <span className="mono">{listOf(parent.columns)}</span>{" "}
            {parent.columns.length === 1 ? "points" : "point"} at its {heldRows(parent)}.
          </span>
          {parent.schema === schema && (
            <wa-button
              size="s"
              appearance="plain"
              onClick={() =>
                store.edit(withChecked(recipe, [parent.table], true), {
                  said: `${parent.table} is filled too.`,
                })
              }
            >
              Add {parent.table}
            </wa-button>
          )}
        </li>
      ))}
      {table.notes.map((note) => (
        <li key={note}>
          <span>{note}</span>
        </li>
      ))}
    </ul>
  );
}

/** SampleRows are the first rows of a table as a fill would write them, so a row is seen to agree with itself. */
function SampleRows({
  table,
  store,
  state,
}: { table: TestDataTable } & Pick<Props, "store" | "state">) {
  const id = useId();
  const open = state.rows.includes(table.name);
  if (table.sampleRows.length === 0) {
    return null;
  }
  return (
    <div className="pair-part">
      <wa-button
        size="s"
        appearance="plain"
        className="data-fold"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        onClick={() =>
          store.set({
            rows: open ? state.rows.filter((t) => t !== table.name) : [...state.rows, table.name],
          })
        }
      >
        <span slot="start">
          <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
        </span>
        Sample rows<span className="wa-visually-hidden"> of {table.name}</span>
      </wa-button>
      {open && (
        <div
          id={id}
          className="data-table-scroll gen-rows"
          tabIndex={0}
          role="group"
          aria-label={`Sample rows of ${table.name}`}
        >
          <table className="data-table">
            <caption>
              The first {formatCount(table.sampleRows.length)} rows of {table.name} as they would be
              written
            </caption>
            <thead>
              <tr>
                {table.columns.map((c) => (
                  <th key={c.name} scope="col" className="mono">
                    {c.name}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {table.sampleRows.map((row, i) => (
                <tr key={i}>
                  {table.columns.map((c, place) => (
                    <td key={c.name} className="mono" title={row.cells[place]?.text}>
                      {c.databaseFills !== "" && row.cells[place]?.isNull !== false ? (
                        <span className="row-absent">{c.databaseFills}</span>
                      ) : isDefault(c) ? (
                        <span className="row-absent">its default</span>
                      ) : (
                        <CellText cell={row.cells[place]} />
                      )}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

/**
 * TableItem is one table of the schema: its box, how many rows it is given, and in chips what a fill will meet. Its
 * columns, each with what makes its values, are folded under it.
 */
export function TableItem({ shown, store, state, generators, schema, onReveal }: Props) {
  const fold = useId();
  const { table, columns } = shown;
  const { recipe } = state;
  const { name } = table;
  const edit = recipe.tables[name];
  const checked = isChecked(recipe, name);
  const open = state.folds.includes(name) || state.found.includes(name);
  const refused = table.refusal !== "";
  const places = checked ? blockedIn(table) : [];
  const per = checked ? edit?.perParent : undefined;
  const parent = table.parents.find((p) => p.foreignKey === per?.foreignKey);
  const mine = yoursIn(edit);
  return (
    <li className="diff-group" data-table={name}>
      <div className="diff pair gen-table" data-off={checked ? undefined : "true"}>
        <wa-checkbox
          size="s"
          checked={checked}
          disabled={refused && !checked}
          onInput={(e) => {
            const on = (e.target as WaCheckbox).checked;
            store.edit(withChecked(recipe, [name], on), {
              said: on ? `${name}: ${countOf(edit?.rows ?? ROWS, "row")}.` : `${name} is left out.`,
              redrawn: table.columns.map((c) => JSON.stringify([name, c.name])),
            });
          }}
        >
          <span className="wa-visually-hidden">Fill </span>
          <span className="diff-object mono">{name}</span>
        </wa-checkbox>
        {checked &&
          (per ? (
            <span className="diff-text text-quiet pair-rows">
              about {countOf(Number(table.rows), "row")}, {perText(per)} a{" "}
              {parent?.table ?? "parent"} row
            </span>
          ) : (
            <CountField
              label="Rows"
              of={`to add to ${name}`}
              className="gen-count"
              value={edit?.rows ?? ROWS}
              min={1}
              onCount={(rows) =>
                store.edit(withTable(recipe, name, { rows }), {
                  said: `${name}: ${countOf(rows, "row")}.`,
                })
              }
            />
          ))}
        {places.length > 0 && (
          <button
            type="button"
            className="chip chip-danger chip-button"
            onClick={() => onReveal(name, places[0]!.column)}
          >
            {formatCount(places.length)} can't be filled
            <span className="wa-visually-hidden"> in {name}</span>
          </button>
        )}
        {checked && table.unreadChecks.length > 0 && (
          <span className="chip chip-warning">
            {countOf(table.unreadChecks.length, "check")} not read
          </span>
        )}
        {table.heldRows > 0n && <span className="chip">holds {heldRows(table)}</span>}
        {checked && table.triggers.length > 0 && (
          <span className="chip">
            <FontAwesomeIcon icon={faBolt} />
            {countOf(table.triggers.length, "trigger")}
          </span>
        )}
        {mine > 0 && <span className="chip">{formatCount(mine)} yours</span>}
        <span className="chip chip-quiet gen-columns-count">
          {countOf(table.columns.length, "column")}
        </span>
        {!refused && (
          <wa-button
            size="s"
            appearance="plain"
            className="diff-more"
            aria-expanded={open}
            aria-controls={open ? fold : undefined}
            onClick={() => store.toggle(name)}
          >
            <span slot="start">
              <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
            </span>
            Show columns<span className="wa-visually-hidden"> of {name}</span>
          </wa-button>
        )}
        {(refused || (checked && table.problem)) && (
          <ul className="data-notes">
            {refused && (
              <li>
                <span className="chip chip-danger">can't fill</span>
                <span>{table.refusal}</span>
              </li>
            )}
            {!refused && table.problem && (
              <li>
                <span className="chip chip-danger">can't fill</span>
                <span>{table.problem.message}</span>
                <Ways
                  ways={waysOn(table.problem, name, "")}
                  onWay={(way) => store.edit(way.apply(recipe))}
                />
              </li>
            )}
          </ul>
        )}
      </div>
      {open && !refused && (
        <div id={fold} className="pair-fold enter" role="group" aria-label={`Plan of ${name}`}>
          {checked ? (
            <>
              <Counted shown={shown} store={store} state={state} />
              <Meets shown={shown} store={store} state={state} schema={schema} />
              <div className="pair-part">
                <h2 className="eyebrow">Columns</h2>
                <ul className="gen-columns" aria-label={`Columns of ${name}`}>
                  {columns.map((column) => (
                    <ColumnItem
                      key={column.name}
                      table={table}
                      column={column}
                      store={store}
                      state={state}
                      generators={generators}
                    />
                  ))}
                </ul>
              </div>
              <SampleRows table={table} store={store} state={state} />
            </>
          ) : (
            <p className="stage-note">
              {name} is left out: none of its {countOf(table.columns.length, "column")} is filled.
              Check it to plan them.
            </p>
          )}
        </div>
      )}
    </li>
  );
}
