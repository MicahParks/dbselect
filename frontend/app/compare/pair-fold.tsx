import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { Link } from "react-router";

import type { DataColumn, DataTable } from "~/gen/dbselect/v1/data_compare_pb";
import { typed } from "~/lib/events";
import { PickMany } from "~/tools/parts";
import {
  narrowed,
  notCompared,
  paired,
  pairName,
  unpaired,
  type Narrow,
  type Pair,
} from "./data-plan";
import type { DataCompare, DataState } from "./data-store";

/**
 * NameSelect picks one of several names, its label before it. An option is named by its place: a name may hold
 * a space, which a value cannot.
 */
function NameSelect({
  label,
  of,
  placeholder,
  names,
  value,
  onPick,
}: {
  label: string;
  /** of ends the label for assistive technology, where the eye has it from what the field stands in. */
  of?: string;
  placeholder: string;
  names: string[];
  value: string;
  onPick: (name: string) => void;
}) {
  return (
    <wa-select
      // The select keeps the label of the option it first showed.
      key={value}
      size="s"
      className="inline-label mono-value pair-select"
      placeholder={placeholder}
      value={value === "" ? "" : String(names.indexOf(value))}
      onInput={(e) => {
        const name = names[Number((e.target as WaSelect).value ?? -1)];
        if (name !== undefined && name !== value) {
          onPick(name);
        }
      }}
    >
      <span slot="label">
        {label}
        {of && <span className="wa-visually-hidden"> {of}</span>}
      </span>
      {names.map((name, place) => (
        <wa-option key={name} value={String(place)}>
          {name}
        </wa-option>
      ))}
    </wa-select>
  );
}

/** typesOf is a pair of columns' types: one where both sides declare the same, else the source's and the target's. */
function typesOf(c: DataColumn): string {
  if (c.sourceType === "" || c.targetType === "" || c.sourceType === c.targetType) {
    return c.targetType || c.sourceType;
  }
  return `${c.sourceType} → ${c.targetType}`;
}

/**
 * PairFold is a pair's narrowing: the source's table it is compared with, the columns compared, each one not
 * compared with its reason, the key, and a condition for each side's rows.
 */
export function PairFold({
  id,
  pair,
  narrow,
  store,
  state,
  tables,
  structureHref,
}: {
  id: string;
  pair: Pair;
  narrow: Narrow;
  store: DataCompare;
  state: DataState;
  tables: readonly DataTable[];
  structureHref: string | undefined;
}) {
  const { table } = pair;
  const { narrowing } = state;
  const name = pairName(table);
  const change = (next: Partial<Narrow>) =>
    store.set({ narrowing: narrowed(narrowing, table, next) });
  const sources = tables.flatMap((t) => (t.source === "" ? [] : [t.source]));
  // A table of the source alone is given to a table of the target that has none.
  const lone = tables.flatMap((t) => (t.source === "" && t.target !== "" ? [t.target] : []));

  if (table.target === "") {
    return (
      <div id={id} className="pair-fold enter" role="group" aria-label={`Narrowing of ${name}`}>
        {lone.length === 0 ? (
          <p className="stage-note">
            Every table of the target is compared with a table of the source already. To compare{" "}
            <span className="mono">{table.source}</span> with one of them, pick it as that table's
            source table.
          </p>
        ) : (
          <NameSelect
            label="Target table"
            placeholder="Pick the target's table to compare it with"
            names={lone}
            value=""
            onPick={(target) =>
              store.set({
                narrowing: paired(narrowing, target, table.source),
                folds: [...state.folds.filter((f) => f !== pair.id), target],
              })
            }
          />
        )}
      </div>
    );
  }

  const columns = table.columns;
  const keyed = columns.filter((c) => c.target !== "" && (c.reason === "" || c.leftOut));
  const names = keyed.map((c) => c.target);
  const free = columns.flatMap((c) => (c.target === "" ? [c.source] : []));
  const differ = notCompared(table).length > 0;
  return (
    <div id={id} className="pair-fold enter" role="group" aria-label={`Narrowing of ${name}`}>
      <div className="pair-source">
        <NameSelect
          label="Source table"
          placeholder="Pick the source's table to compare it with"
          names={sources}
          value={table.source}
          onPick={(source) => store.set({ narrowing: paired(narrowing, table.target, source) })}
        />
        {narrow.byHand && (
          <wa-button
            size="s"
            appearance="outlined"
            onClick={() => store.set({ narrowing: unpaired(narrowing, table.target) })}
          >
            Pair by name again
          </wa-button>
        )}
      </div>
      {table.source !== "" && (
        <>
          <div className="pair-part">
            <h3 className="eyebrow">Columns compared</h3>
            <ul className="pair-columns" aria-label={`Columns of ${name}`}>
              {columns.map((c) => {
                const column = c.target || c.source;
                const able = c.target !== "" && (c.reason === "" || c.leftOut);
                const inKey = table.key.includes(c.target);
                const byHand = narrow.columns.some((p) => p.target === c.target);
                return (
                  <li key={`${c.source} ${c.target}`} className="pair-column">
                    <wa-checkbox
                      size="s"
                      checked={able && !narrow.leftOut.includes(c.target)}
                      disabled={!able || inKey}
                      onInput={(e) =>
                        change({
                          leftOut: (e.target as WaCheckbox).checked
                            ? narrow.leftOut.filter((l) => l !== c.target)
                            : [...narrow.leftOut, c.target],
                        })
                      }
                    >
                      <span className="mono">{column}</span>
                      {c.source !== "" && c.target !== "" && c.source !== c.target && (
                        <span className="mono text-quiet"> from {c.source}</span>
                      )}
                    </wa-checkbox>
                    <span className="pair-type mono">{typesOf(c)}</span>
                    {inKey && <span className="chip chip-quiet">key</span>}
                    {byHand && (
                      <wa-button
                        size="s"
                        appearance="plain"
                        onClick={() =>
                          change({ columns: narrow.columns.filter((p) => p.target !== c.target) })
                        }
                      >
                        Unpair<span className="wa-visually-hidden"> {column}</span>
                      </wa-button>
                    )}
                    {!able && <span className="pair-reason">{c.reason}</span>}
                    {c.source === "" && free.length > 0 && (
                      <NameSelect
                        label="Pair with"
                        of={`a source column, for ${c.target}`}
                        placeholder="a source column"
                        names={free}
                        value=""
                        onPick={(source) =>
                          change({ columns: [...narrow.columns, { source, target: c.target }] })
                        }
                      />
                    )}
                  </li>
                );
              })}
            </ul>
            {differ && structureHref !== undefined && (
              <p className="stage-note">
                The two tables are not built alike.{" "}
                <Link to={structureHref} state={{ needle: table.target }}>
                  Compare their structure
                </Link>{" "}
                to see how, and to bring the target to the source.
              </p>
            )}
          </div>
          <PickMany
            size="s"
            label="Key"
            placeholder={
              table.needsKey && narrow.key.length === 0
                ? "Pick the columns that name one row"
                : "The key both tables have"
            }
            hint="The columns that name one row on both sides. Empty takes the key both tables have."
            names={names}
            picked={narrow.key.map((column) => names.indexOf(column))}
            onPick={(places) => change({ key: places.map((place) => names[place]!) })}
          />
          <div className="pair-where">
            <wa-input
              size="s"
              label="Source rows where"
              className="mono-value"
              placeholder="created_at >= '2026-01-01'"
              autocomplete="off"
              spellcheck={false}
              value={narrow.sourceWhere}
              onInput={(e) => change({ sourceWhere: typed(e) })}
            ></wa-input>
            <wa-input
              size="s"
              label="Target rows where"
              className="mono-value"
              placeholder="created_at >= '2026-01-01'"
              autocomplete="off"
              spellcheck={false}
              value={narrow.targetWhere}
              onInput={(e) => change({ targetWhere: typed(e) })}
            ></wa-input>
          </div>
          <p className="stage-note">
            Each condition is a WHERE in its side's own SQL: only the rows it finds are compared.
          </p>
        </>
      )}
    </div>
  );
}
