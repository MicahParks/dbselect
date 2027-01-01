import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { acrossIcon } from "./commands";
import { ACROSS } from "./model";
import { useOpenAcross } from "./open";

/**
 * AcrossPointer stands where a statement is sent to many databases in turn: whoever meant to join their tables in
 * one statement is shown where that is done.
 */
export function AcrossPointer() {
  const { open, opening } = useOpenAcross();
  return (
    <div className="across-pointer">
      <p className="form-note text-quiet">
        To join tables of several connections in one statement instead:
      </p>
      <wa-button size="s" appearance="outlined" loading={opening} onClick={() => open()}>
        <span slot="start">
          <FontAwesomeIcon icon={acrossIcon} />
        </span>
        {ACROSS}
      </wa-button>
    </div>
  );
}
