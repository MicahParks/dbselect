import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { countOf } from "~/lib/text";

/** CheckedCount is how many differences are checked, at the start of a compare's bar, and how many of them lose data. */
export function CheckedCount({ picked, risky }: { picked: number; risky: number }) {
  return (
    <>
      <strong className="compare-count">
        {picked === 0 ? "Nothing checked" : `${countOf(picked, "change")} checked`}
      </strong>
      {risky > 0 && (
        <span className="chip chip-danger">
          <FontAwesomeIcon icon={faTriangleExclamation} />
          {risky} destructive
        </span>
      )}
    </>
  );
}

/** SqlToggle opens and closes the checked changes' statements, in the element of the id fold. */
export function SqlToggle({
  open,
  fold,
  onToggle,
}: {
  open: boolean;
  fold: string;
  onToggle: () => void;
}) {
  return (
    <wa-button
      size="s"
      appearance="plain"
      aria-expanded={open}
      aria-controls={open ? fold : undefined}
      onClick={onToggle}
    >
      <span slot="start">
        <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
      </span>
      SQL
    </wa-button>
  );
}
