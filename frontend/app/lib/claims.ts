import { useMutation, useQueries } from "@tanstack/react-query";

import { type Chart, ChartAuthor } from "~/gen/dbselect/v1/chart_pb";
import { chartClient, chartUnclaimed, queryClient } from "./api";
import { chartRunQuery, refreshCharts } from "./charts";
import { rememberRan } from "./folder";

/**
 * Unclaimed is a chart that was saved before dbSelect kept who wrote a statement, on a database that cannot hold one to
 * reading: it waits for the customer to say it is theirs, or it ran as the connection's AI login and failed.
 */
export type Unclaimed = "waits" | "failed";

/** unclaimedOf reads it from the error of the chart's run. */
export function unclaimedOf(error: unknown): Unclaimed | undefined {
  const detail = chartUnclaimed(error);
  return detail && (detail.asAiLogin ? "failed" : "waits");
}

/** useUnclaimed is which of the charts are unclaimed, by their runs on a connection. It runs none of them. */
export function useUnclaimed(charts: Chart[], connectionId: string): Chart[] {
  return useQueries({
    queries: charts.map((c) => ({ ...chartRunQuery(c, connectionId), enabled: false })),
    combine: (runs) =>
      charts.filter((c, i) => c.author === ChartAuthor.UNSPECIFIED && unclaimedOf(runs[i]?.error)),
  });
}

/** useClaim says the charts' statements, as they were shown, are the customer's, and runs them again. */
export function useClaim(connectionId: string) {
  return useMutation({
    mutationFn: (charts: Chart[]) =>
      chartClient.claimCharts({
        claims: charts.map(({ id, sql, file }) => ({ id, sql, revision: file?.revision })),
      }),
    onSuccess: async ({ charts }) => {
      charts.forEach(rememberRan);
      await Promise.all(charts.map((c) => refreshCharts(c.id)));
      for (const c of charts) {
        void queryClient.invalidateQueries({ queryKey: ["chartRun", c.id], refetchType: "none" });
        void queryClient.prefetchQuery({ ...chartRunQuery(c, connectionId), staleTime: 0 });
      }
    },
    onError: (_, charts) => Promise.all(charts.map((c) => refreshCharts(c.id))),
  });
}
