import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { useId } from "react";

import { wordOf } from "~/files/kinds";
import { Busy } from "~/components/feedback";
import { isAccess } from "~/access/model";
import { isDump } from "~/files/model";
import { errorMessage } from "~/lib/api";
import { useMedia } from "~/lib/media";
import { useWorkspace } from "~/workspace/context";
import { awaitedBy, sqliteLacks, useDump, waitingFor } from "./model";

const servers: Record<string, string> = {
  PostgreSQL: "PostgreSQL",
  MySQL: "MySQL",
  MariaSQL: "MariaDB",
  MSSQL: "SQL Server",
};

/** useWhoseSql says whose SQL a query over a dump is, or nothing where the connection is no dump. */
function useWhoseSql(): string {
  const { connection } = useWorkspace();
  const dump = useDump(connection);
  if (isAccess(connection)) {
    return "dbSelect runs this over the file with SQLite's SQL. Access's own functions and saved queries are not here.";
  }
  if (!isDump(connection)) {
    return "";
  }
  const server = servers[dump?.dialect ?? ""] ?? "the server";
  return `dbSelect runs this over the file with SQLite's SQL. ${server}'s own functions, types, and views are not here.`.replace(
    ". the",
    ". The",
  );
}

/** DumpSqlChip says at the Query toolbar's end whose SQL a query over a dump is. */
export function DumpSqlChip() {
  const words = useWhoseSql();
  const coarse = useMedia("(pointer: coarse)");
  const id = useId();
  return words === "" ? null : (
    <>
      <button
        type="button"
        id={`${id}sql`}
        className="chip chip-button"
        aria-labelledby={`${id}sql`}
      >
        SQLite's SQL
      </button>
      <wa-tooltip for={`${id}sql`} trigger={coarse ? "click" : "hover focus"}>
        {words}
      </wa-tooltip>
    </>
  );
}

/** DumpSqlLine says it in a tab that has run nothing, where another connection's says fallback. */
export function DumpSqlLine({ fallback }: { fallback: string }) {
  return useWhoseSql() || fallback;
}

/** RunWaits is what a statement waits for: the database, or the tables of a dump it names that are still being read. */
export function RunWaits({ sql }: { sql: string }) {
  const { connection } = useWorkspace();
  const dump = useDump(connection);
  if (!isDump(connection)) {
    return <Busy>Waiting for the database</Busy>;
  }
  const names = dump ? awaitedBy(dump, sql) : [];
  return (
    <Busy>
      {dump && names.length > 0 ? waitingFor(dump, names) : `Reading the ${wordOf(connection)}…`}
    </Busy>
  );
}

/** DumpRefusal adds to SQLite's refusal of a statement over a dump that the SQL is SQLite's, and what it lacks. */
export function DumpRefusal({ error }: { error: unknown }) {
  const { connection } = useWorkspace();
  if (isAccess(connection)) {
    return (
      <span className="callout-next">
        This is an Access database read with SQLite's SQL: a text is in single quotes, texts join
        with ||, and a date is written '2024-05-31'.
      </span>
    );
  }
  if (!isDump(connection)) {
    return null;
  }
  const lacks = sqliteLacks(errorMessage(error));
  return (
    <span className="callout-next">
      This is a {wordOf(connection)} read with SQLite's SQL
      {lacks !== "" && `, which has no ${lacks}`}.
    </span>
  );
}
