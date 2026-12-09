import "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import "@awesome.me/webawesome-pro/dist/components/radio/radio.js";
import type WaRadioGroup from "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import { faChartColumn } from "@fortawesome/sharp-solid-svg-icons/faChartColumn";
import { faTableCells } from "@fortawesome/sharp-solid-svg-icons/faTableCells";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

/** View is how a result is shown: its rows in the grid, or drawn as a chart. */
export type View = "grid" | "chart";

export function ViewSwitch({ view, onChange }: { view: View; onChange: (view: View) => void }) {
  return (
    <wa-radio-group
      className="view-switch label-hidden"
      label="Show as"
      orientation="horizontal"
      size="s"
      value={view}
      onInput={(e) => onChange((e.target as WaRadioGroup).value as View)}
    >
      <wa-radio appearance="button" value="grid">
        <FontAwesomeIcon icon={faTableCells} /> Grid
      </wa-radio>
      <wa-radio appearance="button" value="chart">
        <FontAwesomeIcon icon={faChartColumn} /> Chart
      </wa-radio>
    </wa-radio-group>
  );
}
