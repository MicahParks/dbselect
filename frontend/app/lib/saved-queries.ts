import { queryOptions } from "@tanstack/react-query";

import type { SavedQuery } from "~/gen/dbselect/v1/saved_query_pb";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { queryClient, savedQueryClient } from "./api";
import { folderQuery, POLL } from "./folder";

// Another window may change the list, and any program the folder.
export const savedQueriesQuery = queryOptions({
  queryKey: ["savedQueries"],
  queryFn: () => savedQueryClient.listSavedQueries({}),
  staleTime: 0,
  refetchInterval: POLL,
});

export async function refreshSavedQueries() {
  await Promise.all([
    queryClient.invalidateQueries({ queryKey: savedQueriesQuery.queryKey }),
    queryClient.invalidateQueries({ queryKey: folderQuery.queryKey }),
  ]);
}

/**
 * offeredOn is what a connection's workspace lists: its own saved queries and every connection's, by name. A
 * connection opened without saving it has no kind, so it is offered the files that name none.
 */
export function offeredOn(
  queries: SavedQuery[],
  { savedName, engine }: { savedName: string; engine: Engine },
): SavedQuery[] {
  return queries
    .filter((q) => {
      // A query across connections names its connections itself: it is that screen's, and no other's.
      if (q.across || engine === Engine.ACROSS) {
        return q.across && engine === Engine.ACROSS;
      }
      if (!q.file) {
        return q.connection === "" || (savedName !== "" && q.connection === savedName);
      }
      return savedName === ""
        ? q.file.kind === "" && [0, engine].includes(q.file.engine)
        : q.file.connections.includes(savedName);
    })
    .sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: "base" }));
}
