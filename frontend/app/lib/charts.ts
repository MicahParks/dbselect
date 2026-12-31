import { queryOptions } from "@tanstack/react-query";

import type { Chart } from "~/gen/dbselect/v1/chart_pb";
import type { FolderFile } from "~/gen/dbselect/v1/folder_pb";
import { chartClient, queryClient } from "./api";
import { isFileId, POLL } from "./folder";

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
    refetchInterval: isFileId(id) ? POLL : false,
  });
}

/** chartRunQuery is a chart's rows, run on an open connection. It is run again only when asked. */
export function chartRunQuery(
  { id, sql, file }: Pick<Chart, "id" | "sql"> & { file?: FolderFile },
  connectionId: string,
) {
  return queryOptions({
    queryKey: ["chartRun", id, connectionId, sql],
    queryFn: () => chartClient.runChart({ id, connectionId, revision: file?.revision }),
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
