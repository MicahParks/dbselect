import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useState } from "react";

import { autofocus } from "~/lib/autofocus";
import { own } from "~/lib/events";
import { countOf } from "~/lib/text";
import { cascadeWords } from "./data-run";
import type { DataCompare, DataState } from "./data-store";

/**
 * CascadeDialog is the question a sync is refused with where its deletes reach rows of other tables through
 * foreign keys: each table, what becomes of its rows, and how many. Agreeing sends the sync again with exactly
 * these agreed to; nothing was written before it, and nothing is if the customer goes back.
 */
export function CascadeDialog({
  store,
  state,
  targetName,
}: {
  store: DataCompare;
  state: DataState;
  targetName: string;
}) {
  const { asked } = state;
  // The last question stays drawn while the dialog closes.
  const [last, setLast] = useState(asked);
  if (asked && asked !== last) {
    setLast(asked);
  }
  const cascades = (asked ?? last)?.cascades ?? [];
  const floor = cascades.some((c) => c.more);
  return (
    <wa-dialog
      className="danger-dialog cascade-dialog"
      label="The deletes reach other tables"
      open={asked !== undefined}
      light-dismiss
      onwa-hide={own(() => {
        // Only the customer's own closing goes back: agreeing has answered the question already.
        if (asked) {
          store.decline();
        }
      })}
    >
      <div className="stage-form">
        <p className="danger-lead">
          <FontAwesomeIcon icon={faTriangleExclamation} />
          <span>
            Nothing has been written yet. Rows this sync deletes from {targetName} are referenced by
            rows of other tables, and the database changes those along with them:
          </span>
        </p>
        <ul className="cascade-list" aria-label="Rows of other tables">
          {cascades.map((c) => (
            <li key={`${c.schema} ${c.table} ${c.constraint}`}>
              <span className="chip chip-danger chip-name">
                {c.more && "at least "}
                {countOf(Number(c.rows), "row")}
              </span>
              <span>
                of{" "}
                <strong className="mono">
                  {c.schema}.{c.table}
                </strong>{" "}
                {cascadeWords(c)}
                {c.constraint !== "" && (
                  <span className="text-quiet">
                    , through <span className="mono">{c.constraint}</span>
                  </span>
                )}
              </span>
            </li>
          ))}
        </ul>
        {floor && (
          <p className="stage-note">
            A count that says “at least” is of a chain of keys longer than dbSelect follows: more
            rows than it counted may go.
          </p>
        )}
        <p className="stage-note">
          Agreeing applies the sync with exactly these rows agreed to. If they are others by then,
          it is refused again and asks again.
        </p>
      </div>
      <wa-button slot="footer" appearance="plain" ref={autofocus} onClick={() => store.decline()}>
        Go back
      </wa-button>
      <wa-button slot="footer" variant="danger" onClick={() => store.agree()}>
        Agree and apply
      </wa-button>
    </wa-dialog>
  );
}
