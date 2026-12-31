import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId, useState } from "react";

import type { SchemaDifference, UncomparedRoutine } from "~/gen/dbselect/v1/schema_compare_pb";
import { countOf } from "~/lib/text";
import { makesRoutine } from "./model";

/**
 * RoutineNotes are what is to be said once of a compare's functions and procedures: which of them are not compared,
 * each with why on asking, and whose a new one is.
 */
export function RoutineNotes({
  uncompared,
  differences,
}: {
  uncompared: UncomparedRoutine[];
  differences: SchemaDifference[];
}) {
  const [open, setOpen] = useState(false);
  const list = useId();
  const made = differences.some(makesRoutine);
  if (uncompared.length === 0 && !made) {
    return null;
  }
  return (
    <div className="file-notes">
      <div className="file-note">
        {made && (
          <p>
            A new function or procedure belongs to the login that applies it and has the grants this
            database gives any new one. The source's owner and grants are not copied.
          </p>
        )}
        {uncompared.length > 0 && (
          <p className="file-absent">
            <span>
              {countOf(
                uncompared.length,
                "function or procedure is",
                "functions and procedures are",
              )}{" "}
              not compared.
            </span>
            <wa-button
              size="s"
              appearance="plain"
              aria-expanded={open}
              aria-controls={open ? list : undefined}
              onClick={() => setOpen(!open)}
            >
              <span slot="start">
                <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
              </span>
              {open ? "Hide why" : "Show why"}
            </wa-button>
          </p>
        )}
        {open && (
          <ul
            id={list}
            className="file-columns enter"
            aria-label="Functions and procedures not compared"
          >
            {uncompared.map((r) => (
              <li key={`${r.name} ${r.reason}`}>
                <span className="mono">{r.name}</span>{" "}
                <span className="text-quiet">{r.reason}</span>
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  );
}
