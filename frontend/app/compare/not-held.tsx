import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faClockRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faClockRotateLeft";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

/**
 * NotHeld says a compare's rows are gone from the server, which keeps a session's last few compares and none of
 * a closed connection, and offers the way on: the compare again.
 */
export function NotHeld({ onAgain }: { onAgain: () => void }) {
  return (
    <wa-callout variant="warning" className="not-held" role="alert">
      <span slot="icon">
        <FontAwesomeIcon icon={faClockRotateLeft} />
      </span>
      <strong>This compare is no longer held.</strong> dbSelect keeps the last four compares of a
      session, and lets go of one when a connection of it closes. Its counts are still as they were
      read; its rows are read by comparing again.
      <div className="form-actions">
        <wa-button size="s" appearance="outlined" onClick={onAgain}>
          <span slot="start">
            <FontAwesomeIcon icon={faArrowsRotate} />
          </span>
          Compare again
        </wa-button>
      </div>
    </wa-callout>
  );
}
