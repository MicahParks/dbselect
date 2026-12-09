import { ChartType } from "~/gen/dbselect/v1/chart_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { blankSpec, type Column, type Spec } from "./spec";

// The chart tests' columns and specs.

export const text = (name: string): Column => ({ name, category: TypeCategory.TEXT });
export const number = (name: string): Column => ({ name, category: TypeCategory.NUMBER });
export const date = (name: string): Column => ({ name, category: TypeCategory.DATETIME });

/** spec is bars of revenue by month, changed as patch says. */
export const spec = (patch: Partial<Spec>): Spec => ({
  ...blankSpec(ChartType.BAR, "month", ["revenue"]),
  ...patch,
});
