import { queryOptions } from "@tanstack/react-query";

import { queryClient, snippetClient } from "./api";

// Only this window's screens change the list; another window's change shows when this one is focused again.
export const snippetsQuery = queryOptions({
  queryKey: ["snippets"],
  queryFn: () => snippetClient.listSnippets({}),
  staleTime: 0,
});

export function refreshSnippets() {
  return queryClient.invalidateQueries({ queryKey: snippetsQuery.queryKey });
}
