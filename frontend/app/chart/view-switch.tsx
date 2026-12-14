import { faChartColumn } from "@fortawesome/sharp-solid-svg-icons/faChartColumn";
import { faTableCells } from "@fortawesome/sharp-solid-svg-icons/faTableCells";

import { ViewSwitch as Switch, type ViewChoice } from "~/components/view-switch";

/** View is how a result is shown: its rows in the grid, or drawn as a chart. */
export type View = "grid" | "chart";

const views: ViewChoice<View>[] = [
  { view: "grid", label: "Grid", icon: faTableCells },
  { view: "chart", label: "Chart", icon: faChartColumn },
];

export function ViewSwitch({ view, onChange }: { view: View; onChange: (view: View) => void }) {
  return <Switch label="Show as" view={view} views={views} onChange={onChange} />;
}
