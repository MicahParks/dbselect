import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

/** NotSeen is what no list of dependencies holds, on any engine and on this one: always under one. */
export function NotSeen({ engine }: { engine: readonly string[] }) {
  return (
    <p className="form-note text-quiet">
      Not seen: SQL a routine builds as it runs, other databases, and your application's code.
      {[...new Set(engine)].filter(Boolean).map((sentence) => ` ${sentence}`)}
    </p>
  );
}

/** ShortList is why a list is short: what the login could not read. */
export function ShortList({ unread }: { unread: readonly string[] }) {
  return unread.length === 0 ? null : (
    <wa-callout variant="warning" size="s">
      <span slot="icon">
        <FontAwesomeIcon icon={faTriangleExclamation} />
      </span>
      This list is short. {[...new Set(unread)].join(" ")}
    </wa-callout>
  );
}
