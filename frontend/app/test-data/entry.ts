import { useNavigate } from "react-router";

import { Capability, type Connection } from "~/gen/dbselect/v1/connection_pb";
import { lacks } from "~/lib/engine";
import { testDataHref } from "~/workspace/store";

/** testDataWhy says why a connection is not filled with test data, or "" where it is. */
export function testDataWhy(connection: Connection): string {
  return (
    lacks(connection, Capability.TEST_DATA) ||
    (connection.readOnly ? "This session is read-only, so nothing is filled from it." : "")
  );
}

/** useOpenTestData opens a schema's plan of test data: every table of it, or the one named alone. */
export function useOpenTestData(connection: Connection): (schema: string, table?: string) => void {
  const navigate = useNavigate();
  return (schema, table) =>
    void navigate(testDataHref(connection.id, schema), {
      state: table === undefined ? null : { table },
    });
}
