import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useDeferredValue, useMemo, useState } from "react";

import type { Schema } from "~/gen/dbselect/v1/catalog_pb";
import { useSession } from "~/lib/session";
import { listOf } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { ACROSS, named } from "./model";
import { useOpenAcross, useSources } from "./open";

/**
 * AcrossHint stands under the editor of a connection's own query tab once its statement names another connection
 * before a dot: the table is not this database's, and a query across connections reads both. It carries the
 * statement there.
 */
export function AcrossHint({
  sql,
  catalog,
}: {
  sql: string;
  catalog: { schemas: Pick<Schema, "name" | "relations">[] };
}) {
  const { connection } = useWorkspace();
  const several = (useSession().data?.connections.length ?? 0) > 1;
  const text = useDeferredValue(sql);
  // The connections are asked for only by a statement that could name one.
  const sources = useSources(several && text.includes(".")).data;
  const [dismissed, setDismissed] = useState(false);
  const { open, opening } = useOpenAcross();
  const others = useMemo(() => {
    // Until the catalog is read, a schema of this database could be taken for a connection.
    if (!sources || dismissed || catalog.schemas.length === 0) {
      return [];
    }
    const taken = new Set<string>([connection.database.toLowerCase()]);
    for (const schema of catalog.schemas) {
      taken.add(schema.name.toLowerCase());
      for (const relation of schema.relations) {
        taken.add(relation.name.toLowerCase());
      }
    }
    const candidates = sources.filter(
      (s) => s.connectionId !== connection.id && s.connectionId !== "" && s.unreadable === "",
    );
    return named(text, candidates, taken);
  }, [sources, dismissed, text, catalog, connection]);
  if (others.length === 0) {
    return null;
  }
  const names = listOf(others.map((s) => s.sqlName));
  return (
    <div className="across-hint" role="note">
      <p>
        <span className="mono">{names}</span> {others.length === 1 ? "names" : "name"} another open
        connection. A query across connections joins its tables with these.
      </p>
      <wa-button size="s" appearance="outlined" loading={opening} onClick={() => open(sql)}>
        {ACROSS}
      </wa-button>
      <wa-button size="s" appearance="plain" onClick={() => setDismissed(true)}>
        <FontAwesomeIcon icon={faXmark} />
        <span className="wa-visually-hidden">Dismiss</span>
      </wa-button>
    </div>
  );
}
