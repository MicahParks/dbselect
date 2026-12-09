import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useEffect, useState } from "react";

import type { SchemaDifference } from "~/gen/dbselect/v1/schema_compare_pb";
import { autofocus } from "~/lib/autofocus";
import { own, typed } from "~/lib/events";
import { countOf } from "~/lib/text";
import { described, droppedTables } from "./model";

/**
 * ApplyDialog asks before a compare's ticked changes drop something or may lose data, and names each. A table's
 * drop takes its name typed, as the Structure tab's does; several take the target schema's, which is also what a
 * compare pointed the wrong way round would get wrong.
 */
export function ApplyDialog({
  open,
  targetName,
  targetSchema,
  picked,
  transactional,
  onApply,
  onClose,
}: {
  open: boolean;
  targetName: string;
  targetSchema: string;
  /** picked are the ticked differences, every one that Apply sends. */
  picked: SchemaDifference[];
  /** transactional is a target whose schema changes are applied whole or not at all. */
  transactional: boolean;
  onApply: () => void;
  onClose: () => void;
}) {
  const [entered, setEntered] = useState("");
  useEffect(() => {
    if (open) {
      setEntered("");
    }
  }, [open]);
  const tables = droppedTables(picked);
  const risky = picked.filter((d) => d.destructive);
  // One table is named by itself; several by the schema they all go from.
  const asked = tables.length === 1 ? tables[0]! : targetSchema;
  const ready = tables.length === 0 || entered === asked;
  return (
    <wa-dialog
      className="danger-dialog"
      label={`Apply to ${targetName}`}
      open={open}
      light-dismiss
      onwa-after-hide={own(onClose)}
    >
      <div className="stage-form">
        <p className="danger-lead">
          <FontAwesomeIcon icon={faTriangleExclamation} />
          <span>
            {countOf(risky.length, "of these changes drops", "of these changes drop")} something or
            may lose data in {targetName}.{" "}
            {transactional
              ? "They run in one transaction, all applied or none, and what is dropped is gone once they are."
              : "They run one statement at a time and this database cannot roll a schema change back: a refusal leaves those before it applied."}
          </span>
        </p>
        <ul className="danger-facts" aria-label="What is dropped or may lose data">
          {risky.map((d) => (
            <li key={d.id} className="chip chip-danger chip-name">
              {described(d)}
            </li>
          ))}
        </ul>
        {tables.length > 0 && (
          <wa-input
            label={
              tables.length === 1
                ? `Type ${asked} to drop it and every row in it`
                : `Type ${asked}, the target schema, to drop these ${tables.length} tables and every row in them`
            }
            className="mono-value"
            ref={autofocus}
            autocomplete="off"
            spellcheck={false}
            value={entered}
            onInput={(e) => setEntered(typed(e))}
          ></wa-input>
        )}
      </div>
      <wa-button
        slot="footer"
        appearance="plain"
        ref={tables.length === 0 ? autofocus : undefined}
        onClick={onClose}
      >
        Cancel
      </wa-button>
      <wa-button slot="footer" variant="danger" disabled={!ready} onClick={onApply}>
        Apply {countOf(picked.length, "change")}
      </wa-button>
    </wa-dialog>
  );
}
