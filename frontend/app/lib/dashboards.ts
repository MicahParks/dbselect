import { queryOptions } from "@tanstack/react-query";

import { dashboardClient, queryClient } from "./api";
import { POLL } from "./charts";

// The list is the server's: an AI client adds to it, and another browser may save or delete.
export const dashboardsQuery = queryOptions({
  queryKey: ["dashboards"],
  queryFn: () => dashboardClient.listDashboards({}),
  staleTime: 0,
  refetchInterval: POLL,
});

export async function refreshDashboards() {
  await queryClient.invalidateQueries({ queryKey: dashboardsQuery.queryKey });
}
