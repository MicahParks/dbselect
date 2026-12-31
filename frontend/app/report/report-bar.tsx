import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId } from "react";

import { usePersistedNumber } from "~/lib/persist";
import { countOf } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import type { Counts } from "./model";

/** ReportBar is what the checked findings come to: their count, their file as it will be saved, and the saving. */
export function ReportBar({
  checked,
  queries,
  counts,
  text,
  onSave,
}: {
  checked: number;
  /** queries are the statements whose text is in the file. */
  queries: number;
  counts: Counts;
  /** text is the file, empty with nothing checked. */
  text: string;
  onSave: () => void;
}) {
  const [open, setOpen] = usePersistedNumber("dbselect.reportSql", 0);
  const fold = useId();
  const save = useId();
  const none = text === "";
  const chips = [
    counts.creates > 0 && countOf(counts.creates, "create"),
    counts.changes > 0 && countOf(counts.changes, "change"),
    counts.drops > 0 && countOf(counts.drops, "drop"),
    queries > 0 && countOf(queries, "query text"),
  ].filter((chip) => chip !== false);
  return (
    <section className="compare-bar report-bar" aria-label="Checked findings">
      {open === 1 && (
        <div className="compare-bar-body">
          <div id={fold} className="compare-sql">
            {none ? (
              <p className="stage-note">Check a finding to read its statement.</p>
            ) : (
              <SqlText
                text={text}
                label="Statements of the checked findings"
                className="compare-statements"
              />
            )}
          </div>
        </div>
      )}
      <div className="compare-strip">
        <strong className="compare-count">
          {checked === 0 ? "Nothing checked" : `${countOf(checked, "finding")} checked`}
        </strong>
        {chips.map((chip) => (
          <span key={chip} className="chip">
            {chip}
          </span>
        ))}
        <span className="compare-space"></span>
        <wa-button
          size="s"
          appearance="plain"
          aria-expanded={open === 1}
          aria-controls={open === 1 ? fold : undefined}
          onClick={() => setOpen(open === 1 ? 0 : 1)}
        >
          <span slot="start">
            <FontAwesomeIcon icon={open === 1 ? faChevronDown : faChevronRight} />
          </span>
          SQL
        </wa-button>
        <wa-copy-button
          value={text}
          disabled={none}
          copy-label="Copy the statements"
        ></wa-copy-button>
        <wa-button
          id={save}
          size="s"
          variant="brand"
          className="cta"
          disabled={none}
          onClick={onSave}
        >
          <span slot="start">
            <FontAwesomeIcon icon={faFloppyDisk} />
          </span>
          Save as SQL…
        </wa-button>
        <wa-tooltip for={save}>
          {none
            ? "Check a finding to save its statement"
            : "Save the file. dbSelect runs none of it"}
        </wa-tooltip>
      </div>
    </section>
  );
}
