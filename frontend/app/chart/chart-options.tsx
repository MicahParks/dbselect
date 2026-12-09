import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useId, useState } from "react";

import { ChartType } from "~/gen/dbselect/v1/chart_pb";
import { NameOptions, TypeOptions, picked } from "./fields";
import { MoreOptions } from "./more-options";
import {
  canStack,
  chartTypeText,
  chartTypes,
  fitted,
  numberX,
  round,
  withType,
  withY,
  type Column,
  type Spec,
} from "./spec";

/** NONE is the series select's own word for no series: an option cannot have an empty value and be picked. */
const NONE = "\u0000none";

/**
 * ChartOptions are the controls of a spec: what kind of chart, which columns it draws, and under More options
 * the rest. Beside a chart they are a panel; over one, in a pane too narrow for both, a fold that says what is
 * drawn while it is shut, so the chart keeps the room.
 */
export function ChartOptions({
  spec,
  columns,
  onChange,
  children,
  after,
}: {
  spec: Spec;
  columns: Column[];
  onChange: (spec: Spec) => void;
  /** children sit in the options' head: what is done with the chart as it stands. */
  children?: ReactNode;
  /** after follows More options: a fold of the screen's own. */
  after?: ReactNode;
}) {
  const body = useId();
  const [open, setOpen] = useState(false);
  const slices = round(spec.type);
  const names = columns.map((c) => c.name);
  const drawn =
    spec.y.length > 0 && spec.x !== "" ? `${spec.y.join(", ")} by ${spec.x}` : "nothing drawn yet";
  return (
    <section className="chart-options" aria-label="Chart options" data-open={open}>
      <div className="chart-options-head">
        <button
          type="button"
          className="chart-options-toggle"
          aria-expanded={open}
          aria-controls={body}
          onClick={() => setOpen((before) => !before)}
        >
          <FontAwesomeIcon icon={faChevronRight} className="chart-options-caret" />
          <span className="eyebrow">Options</span>
          <span className="chip">{chartTypeText[spec.type]}</span>
          <span className="chart-options-drawn truncate">{drawn}</span>
        </button>
        <div className="eyebrow chart-options-title">Chart options</div>
        {children && <div className="chart-actions">{children}</div>}
      </div>
      <div id={body} className="chart-options-body">
        <div className="chart-options-fields">
          <wa-select
            label="Chart"
            size="s"
            value={String(spec.type)}
            onInput={(e) => onChange(withType(spec, Number(picked(e)[0]) as ChartType, columns))}
          >
            <TypeOptions types={chartTypes} />
          </wa-select>
          <wa-select
            label={numberX(spec.type) ? "X" : spec.type === ChartType.RADAR ? "Spokes" : "Labels"}
            size="s"
            value={spec.x}
            onInput={(e) => onChange({ ...spec, x: picked(e)[0] ?? "" })}
          >
            <NameOptions names={names} />
          </wa-select>
          <wa-select
            key={slices ? "one" : "many"}
            label={slices ? "Value" : "Values"}
            size="s"
            multiple={!slices}
            max-options-visible={2}
            value={slices ? (spec.y[0] ?? "") : spec.y}
            onInput={(e) => onChange(withY(spec, picked(e)))}
          >
            <NameOptions names={names.filter((name) => name !== spec.x)} />
          </wa-select>
          {spec.type === ChartType.BUBBLE && (
            <wa-select
              label="Size"
              size="s"
              value={spec.size}
              onInput={(e) => onChange({ ...spec, size: picked(e)[0] ?? "" })}
            >
              <NameOptions names={names.filter((name) => name !== spec.x)} />
            </wa-select>
          )}
          {!slices && (
            <wa-select
              label="Split by"
              size="s"
              value={spec.series === "" ? NONE : spec.series}
              disabled={spec.y.length !== 1}
              onInput={(e) => {
                const series = picked(e)[0] ?? NONE;
                onChange(fitted({ ...spec, series: series === NONE ? "" : series }));
              }}
            >
              <wa-option value={NONE}>Nothing</wa-option>
              <NameOptions
                names={names.filter((name) => name !== spec.x && !spec.y.includes(name))}
              />
            </wa-select>
          )}
          {(canStack(spec) || spec.type === ChartType.BAR) && (
            <div className="chart-options-switches">
              {canStack(spec) && (
                <wa-switch
                  size="s"
                  checked={spec.stacked}
                  onInput={(e) => onChange({ ...spec, stacked: (e.target as WaSwitch).checked })}
                >
                  Stacked
                </wa-switch>
              )}
              {spec.type === ChartType.BAR && (
                <wa-switch
                  size="s"
                  checked={spec.horizontal}
                  onInput={(e) =>
                    onChange(fitted({ ...spec, horizontal: (e.target as WaSwitch).checked }))
                  }
                >
                  Sideways
                </wa-switch>
              )}
            </div>
          )}
        </div>
        <MoreOptions spec={spec} columns={columns} onChange={onChange} />
        {after}
      </div>
    </section>
  );
}
