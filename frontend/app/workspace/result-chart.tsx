import { type RefObject, useState } from "react";

import { ChartOptions } from "~/chart/chart-options";
import { ChartView, type ChartViewHandle } from "~/chart/chart-view";
import { SaveChart } from "~/chart/save-chart";
import { blankSpec, guessSpec, type Spec } from "~/chart/spec";
import { ChartType } from "~/gen/dbselect/v1/chart_pb";
import type { ResultColumn } from "~/gen/dbselect/v1/result_pb";

/** Chosen is the chart picked for a result, which holds while its columns do. */
export interface Chosen {
  columns: string;
  spec: Spec;
}

/** useChosen keeps the chart picked for a result through a run that returns the same columns. */
export function useChosen() {
  return useState<Chosen>();
}

/** ResultChart draws a result's rows as a chart, with what picks its kind and its columns, and what keeps it. */
export function ResultChart({
  ref,
  columns,
  cells,
  chosen,
  onChoose,
  sql,
  blocked,
}: {
  ref: RefObject<ChartViewHandle | null>;
  columns: ResultColumn[];
  cells: (string | null)[][];
  chosen: Chosen | undefined;
  onChoose: (chosen: Chosen) => void;
  sql: string;
  blocked?: string;
}) {
  const key = columns.map((c) => c.name).join("\u0000");
  const drawn =
    (chosen?.columns === key ? chosen.spec : undefined) ??
    guessSpec(columns) ??
    blankSpec(ChartType.BAR, columns[0]?.name ?? "", []);
  return (
    <div className="chart-pane">
      <ChartOptions
        spec={drawn}
        columns={columns}
        onChange={(spec) => onChoose({ columns: key, spec })}
      >
        <SaveChart sql={sql} spec={drawn} blocked={blocked} />
      </ChartOptions>
      <ChartView
        ref={ref}
        title={drawn.y.length > 0 ? `${drawn.y.join(", ")} by ${drawn.x}` : "Chart"}
        spec={drawn}
        columns={columns}
        cells={cells}
      />
    </div>
  );
}
