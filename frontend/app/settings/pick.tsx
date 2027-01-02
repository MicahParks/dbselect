import type { ReactNode } from "react";

import type { SavedConnection } from "~/gen/dbselect/v1/connection_pb";
import { savedLetters } from "~/files/letters";
import { engineName } from "~/lib/engine";

/**
 * Pick is a connection as a pick list ticks it, the connections an export takes or an import found: its engine's
 * mark, its name, and its engine, then what else is said of it.
 */
export function Pick({
  connection: c,
  database,
  children,
}: {
  connection: SavedConnection;
  /** database names a database dbSelect has no engine for, in the engine's place. */
  database?: string;
  children?: ReactNode;
}) {
  return (
    <span className="pick">
      <span className="engine-mark" aria-hidden="true">
        {savedLetters(c)}
      </span>
      <span className="pick-name">{c.name}</span>{" "}
      <span className="text-quiet pick-detail">{database ?? engineName(c.engine)}</span>
      {children}
    </span>
  );
}
