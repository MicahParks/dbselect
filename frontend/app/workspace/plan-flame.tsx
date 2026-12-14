import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faMagnifyingGlassMinus } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassMinus";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type CSSProperties, type KeyboardEvent, useRef, useState } from "react";

import { countOf, listOf } from "~/lib/text";
import {
  figure,
  formatCost,
  formatMillis,
  formatRows,
  formatShare,
  titleOf,
  warningText,
  warningsOf,
  type Step,
} from "./plan";
import { HEAT, moved, type Flame, type FlameBy, type FlameCell, type FlameMove } from "./flame";
import { StepMarks, StepName, StepReadings, warningIcons } from "./plan-tree";

/** widthSays is what a cell's width measures, as the graph's key puts it. */
const widthSays: Record<FlameBy, string> = {
  time: "time, with the children's",
  cost: "estimated cost, with the children's: the statement did not run",
  shape: "the plan's shape alone: the database reported no time and no cost",
};

/** colorSays is what a cell's color measures. */
const colorSays: Record<FlameBy, string> = {
  time: "own share of the time",
  cost: "own share of the cost",
  shape: "",
};

/** heatRanges names each step of the color scale by the shares it holds. */
const heatRanges = HEAT.map((from, i) => {
  const to = HEAT[i + 1];
  const percent = (share: number) => `${Math.round(share * 100)}%`;
  return to === undefined
    ? `${percent(from)} or more`
    : from === 0
      ? `under ${percent(to)}`
      : `${Math.round(from * 100)}–${percent(to)}`;
});

/** weighed is what a cell's width stands for, in words: a time, or a cost. */
function weighed(step: Step, by: FlameBy): string {
  if (by === "time") {
    return step.time === undefined ? "" : formatMillis(step.time);
  }
  const cost = figure(step.node, "cost");
  return by === "cost" && cost !== undefined ? `cost ${formatCost(cost)}` : "";
}

/** saidOf names a cell for assistive technology: what the cell shows, as it shows it, then what its color and marks say. */
function saidOf(step: Step, cell: FlameCell, by: FlameBy): string {
  const warnings = warningsOf(step.node).map((w) => warningText[w].one);
  return [
    [titleOf(step.node), weighed(step, by)].filter(Boolean).join(" "),
    by === "shape" ? "" : `${formatShare(cell.share)} its own`,
    warnings.length > 0 ? listOf(warnings) : "",
  ]
    .filter(Boolean)
    .join(", ");
}

const moves: Record<string, FlameMove> = {
  ArrowUp: "up",
  ArrowDown: "down",
  ArrowLeft: "left",
  ArrowRight: "right",
  Home: "first",
  End: "last",
};

/**
 * FlameCells draws a flame graph's cells, each under the step it feeds: on the screen, a tree the keyboard walks,
 * and off it, the picture an export reads back. at is the step the keyboard is on. An export is not live: its file
 * is the reader's to change, which an icon's outline is not, so a warning there is a mark and its words.
 */
export function FlameCells({
  flame,
  steps,
  cells,
  live,
  at,
  onAt,
  onPoint,
  onZoom,
}: {
  flame: Flame;
  steps: Step[];
  cells: FlameCell[];
  live?: boolean;
  at?: number;
  onAt?: (step: number) => void;
  onPoint?: (step: number | undefined) => void;
  onZoom?: (step: number) => void;
}) {
  const tree = useRef<HTMLDivElement>(null);
  const onKeyDown = (event: KeyboardEvent) => {
    if (at === undefined) {
      return;
    }
    const move = moves[event.key];
    if (move) {
      event.preventDefault();
      const next = moved(cells, steps, at, move);
      tree.current?.querySelector<HTMLElement>(`[data-step="${next}"]`)?.focus();
    } else if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      onZoom?.(at);
    }
  };
  return (
    <div
      ref={tree}
      className="flame-cells"
      role="tree"
      aria-label="Flame graph of the plan"
      style={{ "--flame-rows": flame.rows } as CSSProperties}
      onKeyDown={onKeyDown}
    >
      {cells.map((cell) => {
        const step = steps[cell.step]!;
        const warnings = warningsOf(step.node);
        return (
          <div
            key={cell.step}
            role="treeitem"
            aria-level={cell.depth + 1}
            aria-label={saidOf(step, cell, flame.by)}
            tabIndex={at === undefined ? undefined : cell.step === at ? 0 : -1}
            data-step={cell.step}
            className={`flame-cell flame-heat-${cell.heat}${cell.above ? " flame-above" : ""}`}
            style={
              {
                "--flame-depth": cell.depth,
                left: `${cell.x * 100}%`,
                width: `${cell.width * 100}%`,
              } as CSSProperties
            }
            onClick={() => onZoom?.(cell.step)}
            onFocus={() => onAt?.(cell.step)}
            onPointerEnter={() => onPoint?.(cell.step)}
            onPointerLeave={() => onPoint?.(undefined)}
          >
            {live
              ? warnings.map((w) => (
                  <span key={w} className="flame-mark">
                    <FontAwesomeIcon icon={warningIcons[w]} />
                  </span>
                ))
              : warnings.length > 0 && <span className="flame-mark">!</span>}
            <span className="flame-label">
              {titleOf(step.node)}
              {!live &&
                warnings.length > 0 &&
                ` (${listOf(warnings.map((w) => warningText[w].one))})`}
            </span>{" "}
            <span className="flame-value">{weighed(step, flame.by)}</span>
          </div>
        );
      })}
    </div>
  );
}

/**
 * PlanFlame is a plan as a flame graph, the root on top: a step as wide as its time, colored by its own share of
 * it. A click zooms to a step's subtree, the steps over it stay as the way back, and what the pointer or the
 * keyboard is on is spelled out at the foot.
 */
export function PlanFlame({
  flame,
  steps,
  cells,
  root,
  onZoom,
}: {
  flame: Flame;
  steps: Step[];
  /** cells are the ones drawn: all of them, or those of the subtree zoomed to. */
  cells: FlameCell[];
  /** root is the step zoomed to, 0 for the whole plan. */
  root: number;
  onZoom: (step: number) => void;
}) {
  const [focused, setFocused] = useState(root);
  const [pointed, setPointed] = useState<number>();
  const drawn = (step: number | undefined) => cells.find((c) => c.step === step);
  const at = drawn(focused)?.step ?? root;
  const shown = drawn(pointed) ?? drawn(at) ?? cells[0];
  const zoom = (step: number) => {
    setFocused(step);
    onZoom(step);
  };
  return (
    <div
      className="plan-flame"
      onKeyDown={(event) => {
        if (event.key === "Escape" && root !== 0) {
          event.preventDefault();
          event.stopPropagation();
          zoom(0);
        }
      }}
    >
      <div className="flame-key">
        <span className="flame-key-part flame-key-width">
          <span className="eyebrow">Width</span> {widthSays[flame.by]}
        </span>
        {flame.by !== "shape" && (
          <span className="flame-key-part">
            <span className="eyebrow">Color</span> {colorSays[flame.by]}
            <ol className="flame-scale" aria-label="The color scale">
              {heatRanges.map((range, heat) => (
                <li key={heat}>
                  <span className={`flame-swatch flame-heat-${heat}`} aria-hidden="true" />
                  {range}
                </li>
              ))}
            </ol>
          </span>
        )}
        {root !== 0 && (
          <wa-button className="flame-out" size="s" appearance="outlined" onClick={() => zoom(0)}>
            <span slot="start">
              <FontAwesomeIcon icon={faMagnifyingGlassMinus} />
            </span>
            Whole plan
          </wa-button>
        )}
      </div>
      <div className="flame-scroll">
        <FlameCells
          flame={flame}
          steps={steps}
          cells={cells}
          live
          at={at}
          onAt={setFocused}
          onPoint={setPointed}
          onZoom={zoom}
        />
      </div>
      {shown && <FlameFacts step={steps[shown.step]!} cell={shown} flame={flame} />}
    </div>
  );
}

/** FlameFacts spells out one step of the graph: what a cell too narrow for its name, and every other, stands for. */
function FlameFacts({ step, cell, flame }: { step: Step; cell: FlameCell; flame: Flame }) {
  const { node } = step;
  const rows = figure(node, "actualRows");
  const loops = figure(node, "loops");
  const estimated = figure(node, "estimatedRows");
  const cost = figure(node, "cost");
  return (
    <div className="flame-facts">
      <span className="plan-what">
        <StepName node={node} />
        <StepMarks node={node} />
      </span>
      <span className="plan-measures">
        {step.time !== undefined && (
          <span className="plan-measure">
            <span className="text-quiet">time</span> {formatMillis(step.time)}
            {flame.by === "time" && (
              <span className="text-quiet">
                {" "}
                ({formatMillis(step.own)} its own, {formatShare(cell.share)} of the plan)
              </span>
            )}
          </span>
        )}
        {rows !== undefined && (
          <span className="plan-measure">
            <span className="text-quiet">rows</span> {formatRows(rows)}
            {loops !== undefined && loops !== 1 && (
              <span className="text-quiet"> in each of {countOf(loops, "loop")}</span>
            )}
          </span>
        )}
        {estimated !== undefined && (
          <span className="plan-measure">
            <span className="text-quiet">est. rows</span> {formatRows(estimated)}
          </span>
        )}
        {cost !== undefined && (
          <span className="plan-measure">
            <span className="text-quiet">cost</span> {formatCost(cost)}
            {flame.by === "cost" && (
              <span className="text-quiet"> ({formatShare(cell.share)} its own)</span>
            )}
          </span>
        )}
        {node.parallel > 1 && (
          <span className="plan-measure">
            <span className="text-quiet">in</span> {countOf(node.parallel, "process", "processes")}
          </span>
        )}
      </span>
      <StepReadings step={step} />
    </div>
  );
}
