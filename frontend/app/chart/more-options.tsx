import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId } from "react";

import { typed } from "~/lib/events";
import { countOf } from "~/lib/text";
import { ColumnRow } from "./column-row";
import { NameOptions, picked, typedNumber } from "./fields";
import {
  cartesian,
  fitted,
  numberX,
  onRight,
  radial,
  type AxisSpec,
  type Column,
  type ReferenceSpec,
  type Spec,
} from "./spec";

type AxisKey = keyof Pick<Spec, "xAxis" | "leftAxis" | "rightAxis">;

const bounded = (axis: AxisSpec) => axis.min !== undefined || axis.max !== undefined || axis.log;

/** held is what More options holds that is not as a new chart has it, in a few words each. */
function held(spec: Spec): string[] {
  const words = [];
  if (spec.columns.length > 0) {
    words.push(`${countOf(spec.columns.length, "column")} styled`);
  }
  if (spec.tooltip.length > 0) {
    words.push(`tooltip +${spec.tooltip.length}`);
  }
  if (bounded(spec.xAxis) || bounded(spec.leftAxis) || bounded(spec.rightAxis)) {
    words.push("axis set");
  }
  if (spec.references.length > 0) {
    words.push(countOf(spec.references.length, "line"));
  }
  return words;
}

/**
 * MoreOptions are the controls past the first few: how each number column is drawn and written, what a tooltip
 * adds, the axes' ends, and reference lines. They wait in a fold, which says what it holds while it is shut, so
 * the options stay as short as most charts need.
 */
export function MoreOptions({
  spec,
  columns,
  onChange,
}: {
  spec: Spec;
  columns: Column[];
  onChange: (spec: Spec) => void;
}) {
  const right = spec.y.some((column) => onRight(spec, column));
  const axes: [string, AxisKey, boolean][] = [];
  if (numberX(spec.type)) {
    axes.push(["X axis", "xAxis", true]);
  }
  if (cartesian(spec.type) || radial(spec.type)) {
    axes.push([
      radial(spec.type) ? "Spokes" : right ? "Left axis" : "Value axis",
      "leftAxis",
      cartesian(spec.type),
    ]);
  }
  if (right) {
    axes.push(["Right axis", "rightAxis", true]);
  }
  const setAxis = (key: AxisKey, change: Partial<AxisSpec>) =>
    onChange(fitted({ ...spec, [key]: { ...spec[key], ...change } }));
  const setReference = (i: number, change: Partial<ReferenceSpec>) =>
    onChange({
      ...spec,
      references: spec.references.map((r, j) => (j === i ? { ...r, ...change } : r)),
    });

  return (
    <wa-details className="chart-fold chart-more">
      <span slot="summary" className="chart-fold-summary">
        <span>More options</span>
        <span className="chart-fold-chips">
          {held(spec).map((word) => (
            <span key={word} className="chip">
              {word}
            </span>
          ))}
        </span>
      </span>
      <div className="chart-more-sections">
        {spec.y.length > 0 && (
          <section className="chart-more-section" aria-label="Number columns">
            <div className="eyebrow">Columns</div>
            {spec.y.map((column) => (
              <ColumnRow key={column} spec={spec} column={column} onChange={onChange} />
            ))}
          </section>
        )}

        <section className="chart-more-section" aria-label="Tooltip">
          <div className="eyebrow">Tooltip</div>
          <wa-select
            label="Tooltip also shows"
            size="s"
            placeholder="Nothing more"
            multiple
            with-clear
            max-options-visible={2}
            value={spec.tooltip}
            onInput={(e) => onChange({ ...spec, tooltip: picked(e) })}
          >
            <NameOptions names={columns.map((c) => c.name)} />
          </wa-select>
        </section>

        {axes.length > 0 && (
          <section className="chart-more-section" aria-label="Axes">
            <div className="eyebrow">Axes</div>
            {axes.map(([name, key, logs]) => (
              <AxisRow
                key={key}
                name={name}
                axis={spec[key]}
                logs={logs}
                onChange={(change) => setAxis(key, change)}
              />
            ))}
          </section>
        )}

        {cartesian(spec.type) && (
          <section className="chart-more-section" aria-label="Reference lines">
            <div className="eyebrow">Reference lines</div>
            {spec.references.map((ref, i) => (
              <div
                key={i}
                role="group"
                aria-label={`Reference line ${i + 1}`}
                className="chart-more-row chart-more-reference"
              >
                <wa-input
                  label="Value"
                  size="s"
                  type="number"
                  value={String(ref.value)}
                  onChange={(e) => setReference(i, { value: typedNumber(e) ?? ref.value })}
                ></wa-input>
                <wa-input
                  label="Band to"
                  size="s"
                  type="number"
                  placeholder="A line"
                  value={ref.to === undefined ? "" : String(ref.to)}
                  onChange={(e) => setReference(i, { to: typedNumber(e) })}
                ></wa-input>
                <wa-input
                  label="Label"
                  size="s"
                  value={ref.label}
                  onChange={(e) => setReference(i, { label: typed(e) })}
                ></wa-input>
                {right && (
                  <wa-select
                    label="Axis"
                    size="s"
                    value={ref.rightAxis ? "right" : "left"}
                    onInput={(e) => setReference(i, { rightAxis: picked(e)[0] === "right" })}
                  >
                    <wa-option value="left">Left</wa-option>
                    <wa-option value="right">Right</wa-option>
                  </wa-select>
                )}
                <wa-button
                  size="s"
                  appearance="plain"
                  className="chart-more-remove"
                  onClick={() =>
                    onChange({ ...spec, references: spec.references.filter((_, j) => j !== i) })
                  }
                >
                  <FontAwesomeIcon icon={faXmark} />
                  <span className="wa-visually-hidden">Remove the reference line</span>
                </wa-button>
              </div>
            ))}
            <div>
              <wa-button
                size="s"
                appearance="outlined"
                onClick={() =>
                  onChange({
                    ...spec,
                    references: [...spec.references, { label: "", rightAxis: false, value: 0 }],
                  })
                }
              >
                <span slot="start">
                  <FontAwesomeIcon icon={faPlus} />
                </span>
                Add a line
              </wa-button>
            </div>
          </section>
        )}
      </div>
    </wa-details>
  );
}

/** AxisRow is one axis's ends, and whether it is a log axis where one can be. */
function AxisRow({
  name,
  axis,
  logs,
  onChange,
}: {
  name: string;
  axis: AxisSpec;
  logs: boolean;
  onChange: (change: Partial<AxisSpec>) => void;
}) {
  const id = useId();
  return (
    <div role="group" aria-labelledby={id} className="chart-more-group">
      <span id={id} className="chart-more-name">
        {name}
      </span>
      <div className="chart-more-row">
        <wa-input
          label="Min"
          size="s"
          type="number"
          placeholder="Auto"
          value={axis.min === undefined ? "" : String(axis.min)}
          onChange={(e) => onChange({ min: typedNumber(e) })}
        ></wa-input>
        <wa-input
          label="Max"
          size="s"
          type="number"
          placeholder="Auto"
          value={axis.max === undefined ? "" : String(axis.max)}
          onChange={(e) => onChange({ max: typedNumber(e) })}
        ></wa-input>
        {logs && (
          <wa-checkbox
            size="s"
            checked={axis.log}
            onChange={(e) => onChange({ log: (e.target as WaCheckbox).checked })}
          >
            Log
          </wa-checkbox>
        )}
      </div>
    </div>
  );
}
