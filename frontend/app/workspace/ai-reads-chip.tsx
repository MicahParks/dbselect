import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

/**
 * AiReadsChip says that AI clients' queries are refused, on a server that cannot hold a statement to reading, for the
 * login they share with the window. It opens the dialog that says why and makes one that only reads.
 */
export function AiReadsChip({ onOpen }: { onOpen: () => void }) {
  return (
    <button
      type="button"
      className="chip chip-button chip-warning"
      title="AI clients' queries are refused on this connection. See why, and make a login that only reads."
      onClick={onOpen}
    >
      <FontAwesomeIcon icon={faTriangleExclamation} />
      <span className="chip-long">AI read-only: refused</span>
      <span className="chip-short">AI: refused</span>
    </button>
  );
}
