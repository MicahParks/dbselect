import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";

import { Capability } from "~/gen/dbselect/v1/connection_pb";
import type { SchemaChange } from "~/gen/dbselect/v1/schema_compare_pb";
import { client } from "~/lib/api";
import { can } from "~/lib/engine";
import { useWorkspace } from "~/workspace/context";
import { type Judged, judged } from "./impact";

/** Impact is what the changes asked about lock and rewrite, as far as it is read. */
export interface Impact {
  all: Judged[];
  /** oneTransaction is an apply that keeps every lock until its last change is done. */
  oneTransaction: boolean;
  /** reading is an answer still to come, which Apply waits for. */
  reading: boolean;
  /** error is why none came: what the changes lock is then not known. */
  error: Error | null;
  again: () => void;
}

/** SETTLE_MS is how long the changes hold still before they are asked about. */
const SETTLE_MS = 300;

/** keyOf is changes as a key: a sequence's numbers are bigints, which JSON does not write. */
function keyOf(changes: SchemaChange[]): string {
  return JSON.stringify(changes, (_, value: unknown) =>
    typeof value === "bigint" ? value.toString() : value,
  );
}

/** useImpact asks what schema changes lock, scan, and rewrite, where the engine has rules for them. */
export function useImpact(
  schema: string,
  changes: SchemaChange[],
  /** asListed is changes that run in the order given, as the Structure tab's do. */
  asListed: boolean,
): Impact {
  const { connection } = useWorkspace();
  const target = { connectionId: connection.id, schema };
  const asked = useQuery({
    queryKey: ["impact", target, asListed, keyOf(changes)],
    queryFn: async ({ signal }) => {
      // The next change cancels this one before it is sent.
      await new Promise((resolve) => setTimeout(resolve, SETTLE_MS));
      signal.throwIfAborted();
      return client.assessSchemaChanges({ target, changes, asListed }, { signal });
    },
    enabled: changes.length > 0 && can(connection, Capability.CHANGE_IMPACT),
    gcTime: 0,
    retry: false,
  });
  const all = useMemo(() => judged(asked.data), [asked.data]);
  return {
    all,
    oneTransaction: asked.data?.oneTransaction ?? false,
    reading: asked.isEnabled && asked.isFetching && !asked.data,
    error: asked.error,
    again: () => void asked.refetch(),
  };
}
