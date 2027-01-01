import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faPenLine } from "@fortawesome/sharp-solid-svg-icons/faPenLine";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMemo } from "react";
import { Link } from "react-router";

import { Busy } from "~/components/feedback";
import { SqlText } from "~/table/sql-text";
import { useWorkspace } from "~/workspace/context";
import { exampleOf } from "./model";
import { useListed, useSources } from "./open";
import { OpenSources } from "./open-sources";

/**
 * Teach is what the results of a query across connections show before the first run: how a table is named, in a
 * statement over the customer's own open connections that runs as it stands, and what to open where there is
 * nothing to join yet.
 */
export function Teach({ onWrite }: { onWrite: (sql: string) => void }) {
  const { connection } = useWorkspace();
  const sources = useSources();
  const listed = useListed(connection.id);
  const example = useMemo(() => exampleOf(listed), [listed]);
  const closed = (sources.data ?? []).filter((s) => s.connectionId === "" && s.unreadable === "");
  if (sources.isPending) {
    return (
      <div className="results-wait">
        <Busy>Reading the connections</Busy>
      </div>
    );
  }
  return (
    <div className="across-teach enter">
      <h2>One statement, several connections</h2>
      <p>
        Name each table by its connection, <span className="mono">connection.table</span>, and join
        them as if they were in one database. Each database is asked for its own rows and dbSelect
        joins them on this machine. It only reads.
      </p>
      {example ? (
        <>
          <SqlText
            text={example.sql}
            dialect="SQLite"
            label="An example over your connections"
            className="across-teach-sql"
          />
          <div className="form-actions">
            <wa-button size="s" appearance="outlined" onClick={() => onWrite(example.sql)}>
              <span slot="start">
                <FontAwesomeIcon icon={faPenLine} />
              </span>
              Write this statement
            </wa-button>
          </div>
          {!example.joins && (
            <p className="text-quiet">
              {listed.length < 2
                ? "Open a second connection to join its tables with these."
                : "Join it with a table of another connection by a column they share."}
            </p>
          )}
        </>
      ) : (
        <p>
          <strong>
            {listed.length === 0
              ? "No open connection can be read yet."
              : "The open connections have no tables yet."}
          </strong>{" "}
          Open the connections whose tables you want to join.
        </p>
      )}
      {closed.length > 0 && (!example || !example.joins) && (
        <OpenSources names={closed.slice(0, 6).map((s) => s.name)} />
      )}
      {closed.length === 0 && listed.length < 2 && (
        <div className="form-actions">
          <Link to="/connect" className="across-teach-link" viewTransition>
            <FontAwesomeIcon icon={faPlug} /> All connections
          </Link>
        </div>
      )}
      <p className="text-quiet across-teach-other">
        To run one statement on each of many databases instead, open one of them and choose{" "}
        <strong>Run on many databases</strong> in its query tab.
      </p>
    </div>
  );
}
