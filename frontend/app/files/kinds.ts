import { isAccess } from "~/access/model";
import { isBackup } from "~/backup/words";
import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import type { Dump } from "~/gen/dbselect/v1/dump_pb";
import { isDump } from "./model";

/**
 * isWholeFile reports a connection that is a database in a file, which is only read: a dump, a SQL Server backup, or an
 * Access database. Its tables are ever a source.
 */
export function isWholeFile(connection: Connection): boolean {
  return isDump(connection) || isAccess(connection);
}

/** wordOf is what a file whose tables are read out of it is called. */
export function wordOf(of: Connection | Dump | undefined): "backup" | "dump" | "file" {
  if (of === undefined) {
    return "dump";
  }
  if ("madeBy" in of) {
    return of.backup ? "backup" : "dump";
  }
  return isBackup(of) ? "backup" : isDump(of) ? "dump" : "file";
}
