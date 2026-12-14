import { create, type MessageInitShape } from "@bufbuild/protobuf";

import {
  PlanNodeSchema,
  PlanSchema,
  PlanWarning,
  type Plan,
  type PlanNode,
} from "~/gen/dbselect/v1/result_pb";

/** node is a plan's node for a test: its operation, what else it carries, and its children. */
export function node(
  operation: string,
  init: MessageInitShape<typeof PlanNodeSchema> = {},
  ...children: PlanNode[]
): PlanNode {
  return create(PlanNodeSchema, { operation, ...init, children });
}

export function planOf(root: PlanNode, init: MessageInitShape<typeof PlanSchema> = {}): Plan {
  return create(PlanSchema, { root, ...init });
}

/** A sort over a gather of three processes that each scanned: the scan's 900 ms a loop is 900 ms on the clock. */
export const parallel = planOf(
  node(
    "Sort",
    { actualMillis: 1200, loops: 1, actualRows: 10, estimatedRows: 10 },
    node(
      "Gather",
      { actualMillis: 1000, loops: 1, actualRows: 300, estimatedRows: 300 },
      node("Seq Scan", {
        relation: "events",
        actualMillis: 900,
        loops: 3,
        parallel: 3,
        actualRows: 100,
        estimatedRows: 5,
        warnings: [PlanWarning.DISK_READ, PlanWarning.MISESTIMATE],
      }),
    ),
  ),
  { executionMillis: 1210, planningMillis: 0.4 },
);
