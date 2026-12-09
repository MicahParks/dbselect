import { queryOptions } from "@tanstack/react-query";

import type { SavedQuery } from "~/gen/dbselect/v1/saved_query_pb";
import { queryClient, savedQueryClient } from "./api";

// Only this window's screens change the list; another window's change shows when this one is focused again.
export const savedQueriesQuery = queryOptions({
  queryKey: ["savedQueries"],
  queryFn: () => savedQueryClient.listSavedQueries({}),
  staleTime: 0,
});

export function refreshSavedQueries() {
  return queryClient.invalidateQueries({ queryKey: savedQueriesQuery.queryKey });
}

/** offeredOn is what a connection's workspace lists: its own saved queries and every connection's, by name. */
export function offeredOn(queries: SavedQuery[], savedName: string): SavedQuery[] {
  return queries
    .filter((q) => q.connection === "" || (savedName !== "" && q.connection === savedName))
    .sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: "base" }));
}
