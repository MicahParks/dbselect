import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { blockedFact, blocks, type Judged, sizeOf } from "./impact";

/** warnTitle is a confirmation's title: what Apply drops and what it blocks. */
export function warnTitle(drops: boolean, loud: readonly Judged[]): string {
  if (loud.length === 0) {
    return "Apply and drop";
  }
  return drops ? `Apply, drop, and block ${blocks(loud)}` : `Apply and block ${blocks(loud)}`;
}

/** BlocksLead says what one table's changes keep others from while they run, and names each. */
export function BlocksLead({ loud, onSee }: { loud: readonly Judged[]; onSee?: () => void }) {
  const table = loud[0]!.table;
  const all = blocks(loud) === "reads and writes";
  return (
    <>
      <p className="danger-lead">
        <FontAwesomeIcon icon={faTriangleExclamation} />
        <span>
          While this runs, nothing can {all ? "read or write" : "write to"}{" "}
          <span className="mono">
            {table.schema}.{table.name}
          </span>
          , {sizeOf(table)}.{!all && " Reads go on."} How long it lasts grows with the table.
        </span>
      </p>
      <ul className="danger-facts" aria-label="What blocks the table">
        {loud.map((j, i) => (
          <li key={i} className="chip chip-danger chip-name">
            {blockedFact(j, false)}
          </li>
        ))}
      </ul>
      {onSee && loud.some((j) => j.change.gentler) && (
        <wa-button size="s" appearance="outlined" className="impact-see" onClick={onSee}>
          See the gentler way
        </wa-button>
      )}
    </>
  );
}
