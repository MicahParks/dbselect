import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";

import { countOf, formatCount } from "~/lib/text";
import type { Left } from "./committed";

/** listed is how many rows the table names: past it, the copy has them all. */
const listed = 50;

/** LeftRows lists the rows an undo leaves as they are, and why. */
export function LeftRows({ left }: { left: Left[] }) {
  if (left.length === 0) {
    return null;
  }
  return (
    <div className="cascade enter">
      <div className="section-head">
        <h3 className="eyebrow">Left as they are</h3>
        <span className="chip">{countOf(left.length, "row")}</span>
        <wa-copy-button
          value={left.map((r) => `${r.label}\t${r.why}`).join("\n")}
          copy-label="Copy the list"
        ></wa-copy-button>
      </div>
      <div className="data-table-scroll">
        <table className="data-table">
          <thead>
            <tr>
              <th>Row</th>
              <th>Why</th>
            </tr>
          </thead>
          <tbody>
            {left.slice(0, listed).map((r, i) => (
              <tr key={i}>
                <td className="mono">{r.label}</td>
                <td>{r.why.charAt(0).toUpperCase() + r.why.slice(1)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {left.length > listed && (
        <p className="changes-note">and {formatCount(left.length - listed)} more</p>
      )}
      <p className="changes-note">
        dbSelect overwrites no change made after the commit. Edit these rows by hand if they should
        change too.
      </p>
    </div>
  );
}
