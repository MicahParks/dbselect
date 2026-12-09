import { queryOptions } from "@tanstack/react-query";

import { client, queryClient } from "./api";

/**
 * toolsQuery finds the database tools a dump and a restore run: a connection's, fitted to its server, or with no
 * connection every engine's, for the settings. Read each time it is asked for: a tool may have been installed since.
 */
export function toolsQuery(connectionId: string) {
  return queryOptions({
    queryKey: ["tools", connectionId],
    queryFn: () => client.listDatabaseTools({ connectionId }),
    staleTime: 0,
  });
}

/** refreshTools looks for every tool again, after a path of one is saved. */
export function refreshTools() {
  return queryClient.invalidateQueries({ queryKey: ["tools"] });
}

/** TOOLS_SETTINGS is where the settings list the tools and take a path for each. */
export const TOOLS_SETTINGS = "/settings#database-tools";
