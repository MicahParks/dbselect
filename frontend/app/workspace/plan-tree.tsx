import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { isFieldSet } from "@bufbuild/protobuf";
import { faDiagramSubtask } from "@fortawesome/sharp-solid-svg-icons/faDiagramSubtask";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type CSSProperties, useMemo, useState } from "react";

import { PlanNodeSchema, PlanSchema, type Plan, type PlanNode } from "~/gen/dbselect/v1/result_pb";
import { countOf, formatCount, formatDuration } from "~/lib/text";

type Measure = "estimatedRows" | "cost" | "actualRows" | "actualMillis" | "loops";

/** measured is a number the engine reported for the node: an unset one reads as zero. */
function measured(node: PlanNode, field: Measure): number | undefined {
  return isFieldSet(node, PlanNodeSchema.field[field]) ? node[field] : undefined;
}

interface FlatNode {
  node: PlanNode;
  depth: number;
  /** inclusive is the node's time over all its loops, in ms; exclusive leaves out its children's. */
  inclusive: number;
  exclusive: number;
}

function flatten(node: PlanNode, depth: number, out: FlatNode[]): number {
  const inclusive = (measured(node, "actualMillis") ?? 0) * (measured(node, "loops") ?? 1);
  const index = out.length;
  out.push({ node, depth, exclusive: inclusive, inclusive });
  let children = 0;
  for (const child of node.children) {
    children += flatten(child, depth + 1, out);
  }
  out[index]!.exclusive = Math.max(0, inclusive - children);
  return inclusive;
}

function formatNumber(n: number): string {
  return Number.isInteger(n) ? formatCount(n) : n.toFixed(2);
}

/** pretty indents a JSON plan; any other engine's text is shown as it came. */
function pretty(raw: string): string {
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}

/** PlanView draws a statement's plan as an indented tree with rows, cost, and time per node. */
export function PlanView({
  plan,
  duration,
  analyze,
}: {
  plan: Plan;
  duration?: bigint;
  analyze?: boolean;
}) {
  const [raw, setRaw] = useState(false);
  const { nodes, total, estimated, analyzed, costed } = useMemo(() => {
    const nodes: FlatNode[] = [];
    if (plan.root) {
      flatten(plan.root, 0, nodes);
    }
    return {
      nodes,
      total: nodes.reduce((max, n) => Math.max(max, n.inclusive), 0),
      estimated: nodes.some((n) => measured(n.node, "estimatedRows") !== undefined),
      analyzed: nodes.some(
        (n) =>
          measured(n.node, "actualRows") !== undefined ||
          measured(n.node, "actualMillis") !== undefined,
      ),
      costed: nodes.some((n) => measured(n.node, "cost") !== undefined),
    };
  }, [plan]);
  const text = useMemo(() => pretty(plan.raw), [plan.raw]);

  return (
    <div className="plan-view">
      <div className="result-head plan-head">
        <span className="chip chip-brand">
          <FontAwesomeIcon icon={faDiagramSubtask} /> Plan
          {analyze && <span className="plan-fact-quiet"> · analyzed</span>}
        </span>
        <div className="plan-facts">
          {isFieldSet(plan, PlanSchema.field.planningMillis) && (
            <span className="plan-fact-quiet">planning {plan.planningMillis.toFixed(2)} ms</span>
          )}
          {isFieldSet(plan, PlanSchema.field.executionMillis) && (
            <span>execution {plan.executionMillis.toFixed(2)} ms</span>
          )}
          <span>{countOf(nodes.length, "node")}</span>
          {duration !== undefined && (
            <span className="plan-fact-quiet">in {formatDuration(duration)}</span>
          )}
        </div>
        <div className="result-head-actions">
          <wa-switch size="s" checked={raw} onInput={(e) => setRaw((e.target as WaSwitch).checked)}>
            Raw plan
          </wa-switch>
          <wa-copy-button value={text} copy-label="Copy the plan"></wa-copy-button>
        </div>
      </div>
      {raw || nodes.length === 0 ? (
        <pre
          className="plan-raw"
          role="group"
          tabIndex={0}
          aria-label="The plan as the database printed it"
        >
          {text}
        </pre>
      ) : (
        <div
          className="plan-nodes"
          role="table"
          aria-label="Plan"
          tabIndex={0}
          style={{ gridTemplateColumns: columnsOf(estimated, analyzed, costed) }}
        >
          <div className="plan-columns" role="row">
            <span role="columnheader">Node</span>
            {estimated && (
              <span role="columnheader" className="plan-num">
                est. rows
              </span>
            )}
            {analyzed && (
              <span role="columnheader" className="plan-num">
                rows
              </span>
            )}
            {analyzed && (
              <span role="columnheader" className="plan-num">
                loops
              </span>
            )}
            {costed && (
              <span role="columnheader" className="plan-num">
                cost
              </span>
            )}
            {analyzed && (
              <span role="columnheader" className="plan-num">
                time
              </span>
            )}
            {analyzed && <span role="columnheader">own time</span>}
          </div>
          {nodes.map((n, i) => {
            const share = total > 0 ? n.exclusive / total : 0;
            const off = rowsOff(n.node);
            return (
              <div
                key={i}
                role="row"
                className="plan-node"
                style={{ "--depth": n.depth } as CSSProperties}
              >
                <span role="cell" className="plan-name">
                  <span className="plan-indent" aria-hidden="true" />
                  <span className="plan-what">
                    <strong>{n.node.operation}</strong>
                    {n.node.relation && (
                      <span className="plan-relation">
                        <span className="text-quiet">on</span> {n.node.relation}
                      </span>
                    )}
                    {n.node.detail && <span className="text-quiet">{n.node.detail}</span>}
                    {n.node.properties.map((p, j) => (
                      <span key={j} className="plan-cond">
                        <span className="text-quiet">{p.name}: </span>
                        {p.value}
                      </span>
                    ))}
                  </span>
                </span>
                {estimated && (
                  <span role="cell" className="plan-num">
                    {shown(n.node, "estimatedRows")}
                  </span>
                )}
                {analyzed && (
                  <span
                    role="cell"
                    className={off ? "plan-num plan-warn" : "plan-num"}
                    title={off ? "More than ten times off the estimate" : undefined}
                  >
                    {shown(n.node, "actualRows")}
                  </span>
                )}
                {analyzed && (
                  <span role="cell" className="plan-num">
                    {shown(n.node, "loops")}
                  </span>
                )}
                {costed && (
                  <span role="cell" className="plan-num">
                    {formatCost(measured(n.node, "cost"))}
                  </span>
                )}
                {analyzed && (
                  <span role="cell" className="plan-num">
                    {measured(n.node, "actualMillis") !== undefined
                      ? `${n.inclusive.toFixed(2)} ms`
                      : ""}
                  </span>
                )}
                {analyzed && (
                  <span role="cell" className="plan-share">
                    <span className="plan-bar-track">
                      <span
                        className={share > 0.5 ? "plan-bar plan-bar-hot" : "plan-bar"}
                        style={{ width: `${Math.round(share * 100)}%` }}
                      />
                    </span>
                    <span className="plan-percent">
                      {total > 0 ? `${Math.round(share * 100)}%` : ""}
                    </span>
                  </span>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

/** columnsOf is the tree's grid: the node, each number column shown, and the own-time bar. */
function columnsOf(estimated: boolean, analyzed: boolean, costed: boolean): string {
  const numbers = [estimated, analyzed, analyzed, costed, analyzed].filter(Boolean).length;
  return [
    "minmax(12rem, 1fr)",
    ...Array<string>(numbers).fill("max-content"),
    ...(analyzed ? ["8rem"] : []),
  ].join(" ");
}

/** formatCost keeps two digits of a cost under 10: MariaDB's and SQL Server's are fractions. */
function formatCost(n: number | undefined): string {
  if (n === undefined) {
    return "";
  }
  return n >= 10 || n === 0 ? n.toFixed(1) : n.toPrecision(2);
}

/** shown is a count the engine reported, or nothing. */
function shown(node: PlanNode, field: Measure): string {
  const n = measured(node, field);
  return n === undefined ? "" : formatNumber(n);
}

/** rowsOff flags an estimate more than ten times off from the actual row count. */
function rowsOff(node: PlanNode): boolean {
  const estimated = measured(node, "estimatedRows");
  const actual = measured(node, "actualRows");
  if (estimated === undefined || actual === undefined) {
    return false;
  }
  const a = Math.max(actual, 1);
  const e = Math.max(estimated, 1);
  return a / e >= 10 || e / a >= 10;
}
