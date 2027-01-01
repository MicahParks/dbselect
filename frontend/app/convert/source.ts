import { isAccess } from "~/access/model";
import { isDump } from "~/files/model";
import { Capability, type Connection } from "~/gen/dbselect/v1/connection_pb";
import { can } from "~/lib/engine";

/**
 * convertsFrom reports a connection whose tables are made in another: a dump's and an Access database's are, though none
 * is made in either.
 */
export function convertsFrom(connection: Connection): boolean {
  return can(connection, Capability.CONVERT) || isDump(connection) || isAccess(connection);
}

/** convertsInto reports one that another's tables are made in. */
export function convertsInto(connection: Connection): boolean {
  return can(connection, Capability.CONVERT);
}
