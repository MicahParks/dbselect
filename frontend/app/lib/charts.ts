import { queryOptions } from "@tanstack/react-query";

import { chartClient, queryClient } from "./api";

/** POLL is how often a screen asks for the charts and dashboards, to show one an AI client has just made. */
export const POLL = 5_000;

// The list is the server's: an AI client adds to it, and another browser may save or delete.
export const chartsQuery = queryOptions({
  queryKey: ["charts"],
  queryFn: () => chartClient.listCharts({}),
  staleTime: 0,
  refetchInterval: POLL,
});

export function chartQuery(id: string) {
  return queryOptions({
    queryKey: ["chart", id],
    queryFn: () => chartClient.getChart({ id }),
    staleTime: 0,
  });
}

/** chartRunQuery is a chart's rows, run on an open connection. It is run again only when asked. */
export function chartRunQuery(id: string, connectionId: string, sql: string) {
  return queryOptions({
    queryKey: ["chartRun", id, connectionId, sql],
    queryFn: () => chartClient.runChart({ id, connectionId }),
    staleTime: Infinity,
  });
}

/** refreshCharts refetches the list, and one chart when it changed. */
export async function refreshCharts(id?: string) {
  await queryClient.invalidateQueries({ queryKey: chartsQuery.queryKey });
  if (id !== undefined) {
    await queryClient.invalidateQueries({ queryKey: ["chart", id] });
  }
}
