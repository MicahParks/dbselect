import { isBackup } from "~/backup/words";
import { isWholeFile } from "~/files/kinds";
import { Capability, type Connection } from "~/gen/dbselect/v1/connection_pb";
import { can } from "~/lib/engine";

/**
 * convertsFrom reports a connection whose tables are made in another: those of a dump and an Access database are,
 * though none is made in either.
 */
export function convertsFrom(connection: Connection): boolean {
  return can(connection, Capability.CONVERT) || (isWholeFile(connection) && !isBackup(connection));
}

/** convertsInto reports one that another's tables are made in. */
export function convertsInto(connection: Connection): boolean {
  return can(connection, Capability.CONVERT);
}
