import { queryOptions } from "@tanstack/react-query";

import type { ArgumentValue } from "~/gen/dbselect/v1/routine_pb";
import { debugClient } from "~/lib/api";
import { type UnitRef, unitKey } from "./model";

/**
 * debugSourceQuery reads a unit's source as the debugger counts its lines, and the lines that take a breakpoint. Its
 * key is under the relations', so a schema change reads it again.
 */
export function debugSourceQuery(connectionId: string, unit: UnitRef) {
  return queryOptions({
    queryKey: ["relation", connectionId, "debug-source", unitKey(unit)],
    queryFn: async () => {
      const { kind, schema, id, part } = unit;
      const { source } = await debugClient.getDebugSource({
        connectionId,
        unit: { kind, schema, id, part },
      });
      return source ?? null;
    },
    staleTime: Infinity,
  });
}

/**
 * debugCheckQuery asks what stands in the way of debugging a routine and what a run of it would hold. It changes
 * nothing, and is asked again at each start.
 */
export function debugCheckQuery(
  connectionId: string,
  schema: string,
  id: string,
  values: () => ArgumentValue[],
) {
  return queryOptions({
    queryKey: ["relation", connectionId, "debug-check", schema, id],
    queryFn: () =>
      debugClient.checkDebug({
        connectionId,
        call: { what: { case: "routine", value: { schema, id, values: values() } } },
      }),
  });
}
