import { isAcross } from "~/across/model";
import { DumpReadItem } from "~/dump/status";
import { isDump, isFiles } from "~/files/model";
import { engineName } from "~/lib/engine";
import { place } from "~/lib/session";
import { openCount, useTransactions } from "./consoles";
import { useChangedTableCount, useWorkspace } from "./context";

/** StatusBar is the line under the workspace: the server, who is signed in to what, and what waits to be ended. */
export function StatusBar() {
  const workspace = useWorkspace();
  const { connection } = workspace;
  const changed = useChangedTableCount(workspace);
  const transactions = openCount(useTransactions(connection.id));
  return (
    <footer className="statusbar">
      <span className="statusbar-item truncate">
        {/* The version is that of the SQL a query over files is written in. */}
        {isDump(connection) && "Read with "}
        {isFiles(connection) || isAcross(connection)
          ? "SQLite"
          : engineName(connection.engine)}{" "}
        {connection.serverVersion}
      </span>
      <span className="statusbar-item statusbar-identity mono truncate">{place(connection)}</span>
      <span className="statusbar-space" />
      <DumpReadItem />
      {changed > 0 && (
        <span className="statusbar-item statusbar-pending">
          {changed === 1 ? "1 table" : `${changed} tables`} with pending changes
        </span>
      )}
      {transactions > 0 && (
        <span className="statusbar-item statusbar-pending">
          {transactions === 1 ? "1 transaction" : `${transactions} transactions`} open
        </span>
      )}
    </footer>
  );
}
