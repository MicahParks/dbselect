import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { isFieldSet } from "@bufbuild/protobuf";
import { faArrowDown } from "@fortawesome/sharp-solid-svg-icons/faArrowDown";
import { faArrowUp } from "@fortawesome/sharp-solid-svg-icons/faArrowUp";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type CSSProperties, useMemo } from "react";

import { PlanSchema, PlanUnit, type Plan } from "~/gen/dbselect/v1/result_pb";
import {
  figure,
  formatCost,
  formatMeasure,
  formatMillis,
  formatRows,
  rowsSay,
  titleOf,
  type Shape,
} from "./plan";
import { changeOf, changeText, pairsOf, readsOf, rowsOf, type Change } from "./plan-compare";
import { StepMarks, StepName } from "./plan-tree";
import { timeOfDay, type KeptPlan } from "./plans";

const formatBytes = (n: number) => formatMeasure(n, PlanUnit.BYTES);

/** Changed is one number of both plans: the other's, this one's, and under them how far apart they are. */
function Changed({ change, format }: { change: Change; format: (n: number) => string }) {
  const { now, then, by, tone } = change;
  const text = changeText(change, format);
  return (
    <>
      <span className="plan-change-now">
        {now !== undefined && then !== undefined && by !== 0 && (
          <span className="text-quiet">{format(then)} → </span>
        )}
        {now === undefined ? "" : format(now)}
      </span>
      {text && (
        <span className={tone ? `plan-change-by plan-change-${tone}` : "plan-change-by"}>
          {!!by && <FontAwesomeIcon icon={by > 0 ? faArrowUp : faArrowDown} />} {text}
        </span>
      )}
    </>
  );
}

/**
 * PlanComparison sets a plan beside another of its tab: the steps matched by their place in the tree, and each
 * step's time, rows, and own reads as this plan's with how far it is from the other's.
 */
export function PlanComparison({
  plan,
  shape,
  other,
  otherShape,
  onStop,
}: {
  plan: Plan;
  shape: Shape;
  other: KeptPlan;
  otherShape: Shape;
  onStop: () => void;
}) {
  const pairs = useMemo(() => pairsOf(shape.steps, otherShape.steps), [shape, otherShape]);
  // What both ran, they are compared by; a plan that did not run has only its estimates.
  const ran = shape.ran && otherShape.ran;
  const timed = shape.timed && otherShape.timed;
  const columns = [
    {
      name: "time",
      shown: timed,
      of: (p: (typeof pairs)[number]) => changeOf(p.now?.time, p.then?.time, true),
      format: formatMillis,
    },
    {
      name: rowsSay(ran ? "rows" : "est. rows", shape, otherShape),
      shown: ran || (shape.estimated && otherShape.estimated),
      of: (p: (typeof pairs)[number]) => changeOf(rowsOf(p.now, ran), rowsOf(p.then, ran)),
      format: formatRows,
    },
    {
      name: "own reads",
      shown: pairs.some((p) => readsOf(p.now) !== undefined || readsOf(p.then) !== undefined),
      of: (p: (typeof pairs)[number]) => changeOf(readsOf(p.now), readsOf(p.then), true),
      format: formatBytes,
    },
    {
      name: "cost",
      shown: !timed && shape.costed && otherShape.costed,
      of: (p: (typeof pairs)[number]) =>
        changeOf(p.now && figure(p.now.node, "cost"), p.then && figure(p.then.node, "cost"), true),
      format: formatCost,
    },
  ].filter((c) => c.shown);
  const whole = (["executionMillis", "planningMillis"] as const).flatMap((field) => {
    const has = (p: Plan) => (isFieldSet(p, PlanSchema.field[field]) ? p[field] : undefined);
    const change = changeOf(has(plan), has(other.plan), true);
    return change.now === undefined && change.then === undefined
      ? []
      : [{ name: field === "executionMillis" ? "execution" : "planning", change }];
  });
  return (
    <div className="plan-compare">
      <div className="plan-compare-head">
        <p className="plan-compare-with">
          <span className="eyebrow">Compared with</span> the plan of{" "}
          <time dateTime={new Date(other.at).toISOString()}>{timeOfDay(other.at)}</time>
          <span className="plan-compare-sql mono truncate">{other.sql}</span>
        </p>
        <wa-button size="s" appearance="outlined" onClick={onStop}>
          <span slot="start">
            <FontAwesomeIcon icon={faXmark} />
          </span>
          Stop comparing
        </wa-button>
        {whole.length > 0 && (
          <dl className="plan-compare-whole">
            {whole.map(({ name, change }) => (
              <div key={name} className="plan-change">
                <dt className="text-quiet">{name}</dt>
                <dd>
                  <Changed change={change} format={formatMillis} />
                </dd>
              </div>
            ))}
          </dl>
        )}
      </div>
      <div
        className="plan-nodes plan-compare-nodes"
        role="table"
        aria-label="Plan comparison"
        tabIndex={0}
        style={{
          gridTemplateColumns: ["minmax(12rem, 1fr)", ...columns.map(() => "max-content")].join(
            " ",
          ),
        }}
      >
        <div className="plan-columns" role="row">
          <span role="columnheader">Node</span>
          {columns.map((c) => (
            <span key={c.name} role="columnheader" className="plan-num">
              {c.name}
            </span>
          ))}
        </div>
        {pairs.map((pair) => {
          const { now, then } = pair;
          const renamed = now && then && titleOf(now.node) !== titleOf(then.node);
          return (
            <div
              key={pair.path}
              role="row"
              className="plan-node"
              style={{ "--depth": pair.depth } as CSSProperties}
            >
              <span role="cell" className="plan-name">
                <span className="plan-indent" aria-hidden="true" />
                <span className="plan-what">
                  {now ? (
                    <>
                      <StepName node={now.node} />
                      <StepMarks node={now.node} />
                    </>
                  ) : (
                    <span className="plan-gone">
                      <StepName node={then!.node} />
                    </span>
                  )}
                  {!then && <span className="chip chip-quiet">only in this plan</span>}
                  {!now && <span className="chip chip-quiet">only in the other plan</span>}
                  {renamed && (
                    <span className="plan-cond">
                      <span className="text-quiet">in the other plan: </span>
                      {titleOf(then.node)}
                    </span>
                  )}
                </span>
              </span>
              {columns.map((c) => (
                <span key={c.name} role="cell" className="plan-num plan-change" data-label={c.name}>
                  <Changed change={c.of(pair)} format={c.format} />
                </span>
              ))}
            </div>
          );
        })}
      </div>
    </div>
  );
}
