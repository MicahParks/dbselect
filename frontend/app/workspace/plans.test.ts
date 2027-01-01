import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { PlanSchema } from "~/gen/dbselect/v1/result_pb";
import { keepPlan, KEPT, keptPlans } from "./plans";
import { tabPlace } from "./tab-place";

const [tab, other, none] = ["c1", "c2", "c3"].map((id) => tabPlace(id, "tab"));

describe("keepPlan", () => {
  it("keeps a tab's last ten plans, the newest first, and no other tab's", () => {
    for (let i = 0; i < KEPT + 3; i++) {
      keepPlan(tab!, { id: `p${i}`, plan: create(PlanSchema), sql: `SELECT ${i}`, at: i });
    }
    keepPlan(other!, { id: "q", plan: create(PlanSchema), sql: "SELECT 1", at: 0 });
    expect(keptPlans(tab!).map((k) => k.id)).toEqual([
      "p12",
      "p11",
      "p10",
      "p9",
      "p8",
      "p7",
      "p6",
      "p5",
      "p4",
      "p3",
    ]);
    expect(keptPlans(other!).map((k) => k.sql)).toEqual(["SELECT 1"]);
    expect(keptPlans(none!)).toEqual([]);
  });
});
