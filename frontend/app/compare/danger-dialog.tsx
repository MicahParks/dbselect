import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useEffect, useState } from "react";

import { autofocus } from "~/lib/autofocus";
import { own, typed } from "~/lib/events";

/** Typed is a name the customer types to agree: the name, and the field's label, which says what typing it does. */
export interface Typed {
  name: string;
  label: string;
}

/**
 * DangerDialog asks before a compare writes what cannot be taken back, and names each such thing. Where it asks
 * for a name typed, nothing runs until the name is.
 */
export function DangerDialog({
  open,
  label,
  lead,
  facts,
  factsLabel,
  typed: asked,
  action,
  onConfirm,
  onClose,
}: {
  open: boolean;
  label: string;
  lead: ReactNode;
  /** facts name each thing that is lost, and factsLabel names their list. */
  facts: string[];
  factsLabel: string;
  typed?: Typed;
  /** action is the button that goes ahead. */
  action: string;
  onConfirm: () => void;
  onClose: () => void;
}) {
  const [entered, setEntered] = useState("");
  useEffect(() => {
    if (open) {
      setEntered("");
    }
  }, [open]);
  const ready = asked === undefined || entered === asked.name;
  return (
    <wa-dialog
      className="danger-dialog"
      label={label}
      open={open}
      light-dismiss
      onwa-after-hide={own(onClose)}
    >
      <div className="stage-form">
        <p className="danger-lead">
          <FontAwesomeIcon icon={faTriangleExclamation} />
          <span>{lead}</span>
        </p>
        <ul className="danger-facts" aria-label={factsLabel}>
          {facts.map((fact, i) => (
            <li key={i} className="chip chip-danger chip-name">
              {fact}
            </li>
          ))}
        </ul>
        {asked && (
          <wa-input
            label={asked.label}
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
        ref={asked === undefined ? autofocus : undefined}
        onClick={onClose}
      >
        Cancel
      </wa-button>
      <wa-button slot="footer" variant="danger" disabled={!ready} onClick={onConfirm}>
        {action}
      </wa-button>
    </wa-dialog>
  );
}
