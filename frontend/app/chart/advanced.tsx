import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";

import { LegendPosition, LineShape } from "~/gen/dbselect/v1/chart_pb";
import { own, typed } from "~/lib/events";
import { chartTypeText, fitted, type Spec } from "./spec";

const legends: Record<string, LegendPosition> = {
  top: LegendPosition.TOP,
  bottom: LegendPosition.BOTTOM,
  left: LegendPosition.LEFT,
  right: LegendPosition.RIGHT,
  none: LegendPosition.NONE,
};

const shapes: Record<string, LineShape> = {
  smooth: LineShape.SMOOTH,
  stepped: LineShape.STEPPED,
};

const axes = ["xAxis", "leftAxis", "rightAxis"] as const;

function keyOf<T>(values: Record<string, T>, value: T): string | undefined {
  return Object.keys(values).find((key) => values[key] === value);
}

/**
 * advancedText is the spec's settings that have no control of their own, as the config file writes them: the legend,
 * the line shape, and the axes' titles.
 */
export function advancedText(spec: Spec): string {
  const out: Record<string, unknown> = {
    legend: keyOf(legends, spec.legend),
    lineShape: keyOf(shapes, spec.lineShape),
  };
  for (const axis of axes) {
    if (spec[axis].title !== "") {
      out[axis] = { title: spec[axis].title };
    }
  }
  return JSON.stringify(out, null, 2);
}

/** withAdvanced is the spec with the settings text holds, or says what in the text is wrong. */
export function withAdvanced(spec: Spec, text: string): Spec | string {
  let parsed: unknown;
  try {
    parsed = JSON.parse(text.trim() === "" ? "{}" : text);
  } catch {
    return "This is not JSON.";
  }
  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
    return "This is not a JSON object.";
  }
  const values = parsed as Record<string, unknown>;
  const next: Spec = {
    ...spec,
    legend: LegendPosition.UNSPECIFIED,
    lineShape: LineShape.UNSPECIFIED,
    xAxis: { ...spec.xAxis, title: "" },
    leftAxis: { ...spec.leftAxis, title: "" },
    rightAxis: { ...spec.rightAxis, title: "" },
  };
  for (const [key, value] of Object.entries(values)) {
    if (key === "legend" || key === "lineShape") {
      const known = key === "legend" ? legends : shapes;
      if (value === undefined || value === null) {
        continue;
      }
      if (typeof value !== "string" || !(value in known)) {
        return `${key} is one of ${Object.keys(known).join(", ")}.`;
      }
      if (key === "legend") {
        next.legend = legends[value]!;
      } else {
        next.lineShape = shapes[value]!;
      }
    } else if ((axes as readonly string[]).includes(key)) {
      const axis = key as (typeof axes)[number];
      const title = (value as { title?: unknown } | null)?.title;
      if (
        typeof value !== "object" ||
        value === null ||
        Object.keys(value).some((k) => k !== "title") ||
        typeof title !== "string"
      ) {
        return `${key} holds a title and nothing else here: its other settings are under More.`;
      }
      next[axis] = { ...next[axis], title };
    } else {
      return `${key} is not one of legend, lineShape, ${axes.join(", ")}.`;
    }
  }
  const kept = fitted(next);
  if (advancedText(kept) !== advancedText(next)) {
    return `Not all of it applies to a ${chartTypeText[spec.type].toLowerCase()} chart drawn this way.`;
  }
  return kept;
}

/**
 * AdvancedOptions are the settings with no control of their own, as JSON in a fold: what an AI client may set, and
 * this keeps editable here, as everything in the config file is. The page holds the text while it is being edited,
 * and whether the fold is open, since a toolbar's item opens it too.
 */
export function AdvancedOptions({
  text,
  error,
  open,
  onToggle,
  onInput,
}: {
  text: string;
  error: string | undefined;
  open: boolean;
  onToggle: (open: boolean) => void;
  onInput: (text: string) => void;
}) {
  return (
    <wa-details
      className="chart-fold chart-advanced"
      open={open}
      onwa-show={own(() => onToggle(true))}
      onwa-hide={own(() => onToggle(false))}
    >
      <span slot="summary" className="chart-fold-summary">
        <span>Advanced</span>
        {error && (
          <span className="chart-fold-chips">
            <span className="chip chip-danger">not valid</span>
          </span>
        )}
      </span>
      <div className="chart-advanced-body">
        <p className="form-note text-quiet">
          The legend, the line shape, and the axes' titles, as the config file holds them. An AI
          client sets these too.
        </p>
        <wa-textarea
          label="Advanced settings"
          className="label-hidden mono-value"
          size="s"
          rows={7}
          resize="vertical"
          value={text}
          onInput={(e) => onInput(typed(e))}
        ></wa-textarea>
        {error && <p className="field-error">{error}</p>}
      </div>
    </wa-details>
  );
}
