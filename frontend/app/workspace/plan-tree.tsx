import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { faHardDrive } from "@fortawesome/sharp-solid-svg-icons/faHardDrive";
import { faScaleUnbalanced } from "@fortawesome/sharp-solid-svg-icons/faScaleUnbalanced";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { CSSProperties } from "react";

import { PlanWarning, type PlanNode } from "~/gen/dbselect/v1/result_pb";
import { countOf } from "~/lib/text";
import {
  figure,
  formatCost,
  formatMillis,
  formatRows,
  formatShare,
  readingsOf,
  rowsSay,
  warningText,
  warningsOf,
  type Shape,
  type Step,
  type Warning,
} from "./plan";

/** warningIcons draws each warning the same wherever a plan shows it. */
export const warningIcons: Record<Warning, IconDefinition> = {
  [PlanWarning.SPILL]: faFloppyDisk,
  [PlanWarning.DISK_READ]: faHardDrive,
  [PlanWarning.MISESTIMATE]: faScaleUnbalanced,
};

/** StepName is what a step is: its operation, what it reads, and the rest of its line. */
export function StepName({ node }: { node: PlanNode }) {
  return (
    <>
      <strong>{node.operation}</strong>
      {node.relation && (
        <span className="plan-relation">
          <span className="text-quiet">on</span> {node.relation}
        </span>
      )}
      {node.detail && <span className="text-quiet">{node.detail}</span>}
    </>
  );
}

/** StepMarks are a step's warnings, each a chip of its icon and its name. */
export function StepMarks({ node }: { node: PlanNode }) {
  return warningsOf(node).map((w) => (
    <span key={w} className="chip chip-warning plan-mark" title={warningText[w].says}>
      <FontAwesomeIcon icon={warningIcons[w]} />
      {warningText[w].one}
    </span>
  ));
}

/** StepReadings are a step's measures: each its own number, and its total, with its children's, where that is more. */
export function StepReadings({ step }: { step: Step }) {
  const readings = readingsOf(step);
  if (readings.length === 0) {
    return null;
  }
  return (
    <span className="plan-measures">
      {readings.map((r) => (
        <span key={r.name} className="plan-measure">
          <span className="text-quiet">{r.name}</span> {r.own}
          {r.total && (
            <span className="text-quiet">{r.own ? ` (${r.total} total)` : `${r.total} total`}</span>
          )}
        </span>
      ))}
    </span>
  );
}

/** columnsOf is the tree's grid: the node, each number column shown, and the own-time bar. */
function columnsOf(numbers: number, bar: boolean): string {
  return [
    "minmax(14rem, 1fr)",
    ...Array<string>(numbers).fill("max-content"),
    ...(bar ? ["8rem"] : []),
  ].join(" ");
}

/**
 * PlanTree draws a plan as an indented tree, a step a row: what it is, its warnings, its measures, and its
 * properties, beside the numbers the plan has.
 */
export function PlanTree({ shape }: { shape: Shape }) {
  const { steps, total, estimated, costed, ran, looped, timed } = shape;
  const numbers = [estimated, ran, looped, costed, timed].filter(Boolean).length;
  const measured = steps.some((s) => s.node.measures.length > 0);
  return (
    <>
      <div
        className="plan-nodes"
        role="table"
        aria-label="Plan"
        tabIndex={0}
        style={{ gridTemplateColumns: columnsOf(numbers, timed) }}
      >
        <div className="plan-columns" role="row">
          <span role="columnheader">Node</span>
          {estimated && (
            <span role="columnheader" className="plan-num">
              {rowsSay("est. rows", shape)}
            </span>
          )}
          {ran && (
            <span role="columnheader" className="plan-num">
              {rowsSay("rows", shape)}
            </span>
          )}
          {looped && (
            <span role="columnheader" className="plan-num">
              loops
            </span>
          )}
          {costed && (
            <span role="columnheader" className="plan-num">
              cost
            </span>
          )}
          {timed && (
            <span role="columnheader" className="plan-num">
              time
            </span>
          )}
          {timed && <span role="columnheader">own time</span>}
        </div>
        {steps.map((s) => (
          <PlanRow key={s.index} step={s} shape={shape} share={total > 0 ? s.own / total : 0} />
        ))}
      </div>
      {(shape.repeats || timed || measured) && (
        <wa-details appearance="plain" className="plan-foot">
          <span slot="summary">What these numbers count</span>
          <ul>
            {shape.repeats && (
              <li>
                Rows and estimated rows are one loop's. A step's loops are how many times it ran.
              </li>
            )}
            {timed && (
              <li>
                Time is a step's over all its loops, with its children's. Own time leaves the
                children's out, and its bar is its share of the plan's.
              </li>
            )}
            {steps.some((s) => s.node.parallel > 1) && (
              <li>
                A step that ran in several processes at once shows the time on the clock, not their
                sum.
              </li>
            )}
            {measured && (
              <li>A measure, such as Read, is the step's own. Its total adds its children's.</li>
            )}
          </ul>
        </wa-details>
      )}
    </>
  );
}

function PlanRow({ step, shape, share }: { step: Step; shape: Shape; share: number }) {
  const { node } = step;
  const { estimated, costed, ran, looped, timed } = shape;
  const number = (field: "estimatedRows" | "actualRows" | "loops") => {
    const n = figure(node, field);
    return n === undefined ? "" : formatRows(n);
  };
  const cost = figure(node, "cost");
  const off = node.warnings.includes(PlanWarning.MISESTIMATE);
  return (
    <div role="row" className="plan-node" style={{ "--depth": step.depth } as CSSProperties}>
      <span role="cell" className="plan-name">
        <span className="plan-indent" aria-hidden="true" />
        <span className="plan-what">
          <StepName node={node} />
          {node.parallel > 1 && (
            <span
              className="chip chip-quiet"
              title="It ran in this many processes at once, the leader among them"
            >
              {countOf(node.parallel, "process", "processes")}
            </span>
          )}
          {figure(node, "loops") === 0 && <span className="chip chip-quiet">never ran</span>}
          <StepMarks node={node} />
          <StepReadings step={step} />
          {node.properties.map((p, j) => (
            <span key={j} className="plan-cond">
              <span className="text-quiet">{p.name}: </span>
              {p.value}
            </span>
          ))}
        </span>
      </span>
      {estimated && (
        <span role="cell" className="plan-num">
          {number("estimatedRows")}
        </span>
      )}
      {ran && (
        <span
          role="cell"
          className={off ? "plan-num plan-warn" : "plan-num"}
          title={off ? warningText[PlanWarning.MISESTIMATE].says : undefined}
        >
          {number("actualRows")}
        </span>
      )}
      {looped && (
        <span role="cell" className="plan-num">
          {number("loops")}
        </span>
      )}
      {costed && (
        <span role="cell" className="plan-num">
          {cost === undefined ? "" : formatCost(cost)}
        </span>
      )}
      {timed && (
        <span role="cell" className="plan-num">
          {step.time === undefined ? "" : formatMillis(step.time)}
        </span>
      )}
      {timed && (
        <span role="cell" className="plan-share">
          <span className="plan-bar-track">
            <span
              className={share > 0.5 ? "plan-bar plan-bar-hot" : "plan-bar"}
              style={{ width: `${Math.round(share * 100)}%` }}
            />
          </span>
          <span className="plan-percent">{step.time === undefined ? "" : formatShare(share)}</span>
        </span>
      )}
    </div>
  );
}
