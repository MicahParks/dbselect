import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type WaCombobox from "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import { faSliders } from "@fortawesome/sharp-solid-svg-icons/faSliders";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId } from "react";

import type { Cell } from "~/gen/dbselect/v1/result_pb";
import {
  TestDataSettings,
  type TestDataColumn,
  type TestDataGeneratorInfo,
  type TestDataTable,
} from "~/gen/dbselect/v1/test_data_pb";
import { CountField } from "./count-field";
import {
  labelOf,
  needsFilling,
  offered,
  plain,
  samplesOf,
  waysOn,
  withColumn,
  type ColumnEdit,
  type Generator,
  type Way,
} from "./model";
import { SettingsLine } from "./settings-line";
import { keyOf, type TestData, type TestDataState } from "./store";

/** CellText is a value a fill would write, NULL told from empty text. */
export function CellText({ cell }: { cell: Cell | undefined }) {
  if (!cell || cell.isNull || cell.absent) {
    return <span className="row-absent">NULL</span>;
  }
  return cell.text === "" ? <span className="row-absent">empty</span> : <>{cell.text}</>;
}

/** isDefault reports a column left to its own default, whose values only the database knows. */
export function isDefault(column: TestDataColumn): boolean {
  return column.generator?.id === "default";
}

/** Ways are the buttons that put right what cannot be filled. */
export function Ways({ ways, onWay }: { ways: readonly Way[]; onWay: (way: Way) => void }) {
  return ways.map((way) => (
    <wa-button key={way.id} size="s" appearance="outlined" onClick={() => onWay(way)}>
      {way.label}
    </wa-button>
  ));
}

/** Samples are the first values a column would be given, in the shape of three while they are being made. */
function Samples({
  table,
  column,
  making,
}: {
  table: TestDataTable;
  column: TestDataColumn;
  making: boolean;
}) {
  const cells = samplesOf(table, column);
  if (making) {
    return (
      <div className="gen-samples" aria-hidden="true">
        {[0, 1, 2].map((i) => (
          <wa-skeleton key={i} effect="sheen"></wa-skeleton>
        ))}
      </div>
    );
  }
  return cells.length === 0 || isDefault(column) ? (
    <span></span>
  ) : (
    <ul className="gen-samples" aria-label={`Samples of ${column.name}`}>
      {cells.map((cell, i) => (
        <li key={i} className="mono" title={cell.isNull ? undefined : cell.text}>
          <CellText cell={cell} />
        </li>
      ))}
    </ul>
  );
}

/**
 * ColumnItem is one column of a table's plan on a line: its generator, how often it is NULL, and samples of it. What
 * its generator may be told, what is wrong with it, and the way back to the guess are under the line.
 */
export function ColumnItem({
  table,
  column,
  store,
  state,
  generators,
}: {
  table: TestDataTable;
  column: TestDataColumn;
  store: TestData;
  state: TestDataState;
  generators: readonly TestDataGeneratorInfo[];
}) {
  const id = useId();
  const { recipe, redrawn, settings: opened, planning } = state;
  const key = keyOf(table.name, column.name);
  const mine = recipe.tables[table.name]?.columns?.[column.name];
  const chips = (
    <>
      {column.key && <span className="chip chip-quiet">key</span>}
      {column.unique && !column.key && <span className="chip chip-quiet">unique</span>}
      {column.references !== "" && (
        <span className="chip chip-quiet">
          <span aria-hidden="true">→</span>
          <span className="wa-visually-hidden">points at </span> {column.references}
        </span>
      )}
    </>
  );
  const name = (
    <div className="gen-name">
      <span className="mono">{column.name}</span>
      <span className="pair-type mono">{column.type}</span>
      {chips}
    </div>
  );
  if (column.databaseFills !== "") {
    return (
      <li className="gen-column" data-column={column.name}>
        {name}
        <div className="gen-database">
          <span className="chip chip-quiet">the database fills it</span>
          <span className="text-quiet">{column.databaseFills}</span>
        </div>
      </li>
    );
  }

  const offers = offered(generators, column);
  const planned = plain(column.generator);
  const chosen = mine?.generator?.id ?? planned.id;
  const info = generators.find((g) => g.id === chosen);
  const guess = generators.find((g) => g.id === column.guess?.id);
  const settings = info?.settings ?? TestDataSettings.NONE;
  const holds = planned.id === chosen ? planned : { id: chosen };
  // Where a sequence goes on from is the plan's to find each time, so it is kept only once it is typed.
  const generator: Generator = { ...holds, start: "", ...mine?.generator };
  const set = info !== undefined && settings !== TestDataSettings.NONE;
  const allNull = chosen === "null";
  const wrong = column.problem;
  const open = set && (opened.includes(key) || (wrong?.setting ?? "") !== "");
  const change = (choice: ColumnEdit) =>
    store.edit(withColumn(recipe, table.name, column.name, choice), { redrawn: [key] });
  const pick = (next: string) => {
    const other = generators.find((g) => g.id === next);
    if (other && needsFilling(other.settings) && !opened.includes(key)) {
      store.set({ settings: [...opened, key] });
    }
    change({
      ...mine,
      generator: next === column.guess?.id ? undefined : { id: next },
    });
  };
  const making = planning && (redrawn === "all" || redrawn.includes(key));

  return (
    <li className="gen-column" data-column={column.name}>
      {name}
      <wa-combobox
        // The field keeps the label of the option it was given while one is typed.
        key={chosen}
        size="s"
        className="inline-label gen-generator"
        placeholder="Choose one"
        value={chosen}
        onInput={(e) => {
          const next = (e.target as WaCombobox).value;
          if (typeof next === "string" && next !== chosen && offers.some((g) => g.id === next)) {
            pick(next);
          }
        }}
      >
        <span slot="label">
          Generator<span className="wa-visually-hidden"> for {column.name}</span>
        </span>
        {offers.map((g) => (
          <wa-option key={g.id} value={g.id} label={labelOf(g, column)}>
            {labelOf(g, column)}
            {g.id === guess?.id && <span slot="end">guessed</span>}
          </wa-option>
        ))}
      </wa-combobox>
      <CountField
        id={`${id}null`}
        label="NULL"
        of={`percent in ${column.name}`}
        className="gen-null"
        value={allNull ? 100 : (mine?.nullPercent ?? column.nullPercent)}
        max={100}
        disabled={!column.nullable || allNull}
        end="%"
        onCount={(nullPercent) => change({ ...mine, nullPercent })}
      />
      {!column.nullable && <wa-tooltip for={`${id}null`}>{column.name} is NOT NULL.</wa-tooltip>}
      <Samples table={table} column={column} making={making} />
      {set ? (
        <wa-button
          size="s"
          appearance="plain"
          className="gen-more"
          aria-expanded={open}
          aria-controls={open ? `${id}settings` : undefined}
          onClick={() =>
            store.set({
              settings: opened.includes(key) ? opened.filter((k) => k !== key) : [...opened, key],
            })
          }
        >
          <span slot="start">
            <FontAwesomeIcon icon={faSliders} />
          </span>
          Settings<span className="wa-visually-hidden"> of {column.name}</span>
        </wa-button>
      ) : (
        <span className="gen-more"></span>
      )}
      {open && (
        <SettingsLine
          key={`${chosen} ${planned.id === chosen}`}
          id={`${id}settings`}
          column={column}
          settings={settings}
          generator={generator}
          start={planned.id === chosen ? (planned.start ?? "") : ""}
          today={recipe.today}
          tables={(state.plan?.tables ?? []).filter((t) => t.columns.length > 0)}
          onChange={(next) => change({ ...mine, generator: { ...generator, ...next } })}
        />
      )}
      {((wrong && wrong.setting === "") || column.notes.length > 0) && (
        <ul className="data-notes gen-under">
          {wrong && wrong.setting === "" && (
            <li>
              <span className="chip chip-danger">can't fill</span>
              <span>{wrong.message}</span>
              <Ways
                ways={waysOn(wrong, table.name, column.name)}
                onWay={(way) => store.edit(way.apply(recipe), { redrawn: [key] })}
              />
            </li>
          )}
          {column.notes.map((note) => (
            <li key={note}>
              <span>{note}</span>
            </li>
          ))}
        </ul>
      )}
      {mine && (
        <div className="gen-under gen-yours">
          <span className="chip">yours</span>
          <wa-button size="s" appearance="plain" onClick={() => change({})}>
            {mine.generator && guess ? `Back to ${labelOf(guess, column)}` : "Back to the guess"}
            <span className="wa-visually-hidden"> for {column.name}</span>
          </wa-button>
        </div>
      )}
    </li>
  );
}
