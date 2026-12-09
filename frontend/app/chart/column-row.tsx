import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import { useId } from "react";

import { ChartType, NumberStyle } from "~/gen/dbselect/v1/chart_pb";
import { typed } from "~/lib/events";
import { NameOptions, TypeOptions, picked, typedNumber } from "./fields";
import { UNITS } from "./format";
import {
  canSplitAxes,
  drawnAs,
  mixTypes,
  mixable,
  styleOf,
  withStyle,
  type FormatSpec,
  type Spec,
} from "./spec";

const styleText: Record<NumberStyle, string> = {
  [NumberStyle.UNSPECIFIED]: "Number",
  [NumberStyle.CURRENCY]: "Currency",
  [NumberStyle.PERCENT]: "Percent",
  [NumberStyle.UNIT]: "Unit",
};

const plain: FormatSpec = {
  style: NumberStyle.UNSPECIFIED,
  currency: "",
  unit: "",
  compact: false,
};

/** ColumnRow is one number column's way of drawing and of writing its numbers. */
export function ColumnRow({
  spec,
  column,
  onChange,
}: {
  spec: Spec;
  column: string;
  onChange: (spec: Spec) => void;
}) {
  const style = styleOf(spec, column);
  const format = style.format ?? plain;
  const setFormat = (change: Partial<FormatSpec>) =>
    onChange(withStyle(spec, column, { format: { ...format, ...change } }));
  const units = UNITS.includes(format.unit) || format.unit === "" ? UNITS : [format.unit, ...UNITS];
  const name = useId();
  // Each control's label is shown: Web Awesome's select with a hidden one has no name axe accepts.
  return (
    <div role="group" aria-labelledby={name} className="chart-more-group">
      <span id={name} className="chart-more-name mono">
        {column}
      </span>
      <div className="chart-more-row">
        {mixable(spec) && (
          <wa-select
            label="Draw as"
            size="s"
            value={String(drawnAs(spec, column))}
            onInput={(e) => {
              const type = Number(picked(e)[0]) as ChartType;
              onChange(
                withStyle(spec, column, {
                  type: type === spec.type ? ChartType.UNSPECIFIED : type,
                }),
              );
            }}
          >
            <TypeOptions types={mixTypes} />
          </wa-select>
        )}
        {canSplitAxes(spec) && (
          <wa-select
            label="Axis"
            size="s"
            value={style.rightAxis ? "right" : "left"}
            onInput={(e) =>
              onChange(withStyle(spec, column, { rightAxis: picked(e)[0] === "right" }))
            }
          >
            <wa-option value="left">Left</wa-option>
            <wa-option value="right">Right</wa-option>
          </wa-select>
        )}
        <wa-select
          label="Format"
          size="s"
          value={String(format.style)}
          onInput={(e) => {
            const style = Number(picked(e)[0]) as NumberStyle;
            setFormat({
              style,
              currency: style === NumberStyle.CURRENCY ? format.currency || "USD" : "",
              unit: style === NumberStyle.UNIT ? format.unit || "second" : "",
            });
          }}
        >
          {[
            NumberStyle.UNSPECIFIED,
            NumberStyle.CURRENCY,
            NumberStyle.PERCENT,
            NumberStyle.UNIT,
          ].map((s) => (
            <wa-option key={s} value={String(s)}>
              {styleText[s]}
            </wa-option>
          ))}
        </wa-select>
        {format.style === NumberStyle.CURRENCY && (
          <wa-input
            label="Currency"
            size="s"
            maxlength={3}
            placeholder="USD"
            value={format.currency}
            // A code is taken once it is whole: a part of one is no currency to write.
            onInput={(e) => {
              const code = typed(e).toUpperCase();
              if (/^[A-Z]{3}$/.test(code)) {
                setFormat({ currency: code });
              }
            }}
          ></wa-input>
        )}
        {format.style === NumberStyle.UNIT && (
          <wa-select
            label="Unit"
            size="s"
            value={format.unit}
            onInput={(e) => setFormat({ unit: picked(e)[0] ?? "" })}
          >
            <NameOptions names={units} />
          </wa-select>
        )}
        <wa-input
          label="Decimals"
          size="s"
          type="number"
          min={0}
          max={20}
          placeholder="Auto"
          value={format.decimals === undefined ? "" : String(format.decimals)}
          onChange={(e) => {
            const n = typedNumber(e);
            setFormat({
              decimals: n === undefined ? undefined : Math.min(20, Math.max(0, Math.round(n))),
            });
          }}
        ></wa-input>
        <wa-checkbox
          size="s"
          checked={format.compact}
          onChange={(e) => setFormat({ compact: (e.target as WaCheckbox).checked })}
        >
          1.2K
        </wa-checkbox>
      </div>
    </div>
  );
}
