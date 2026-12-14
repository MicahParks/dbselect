import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useRef } from "react";
import { Outlet, redirect, type ShouldRevalidateFunctionArgs, useParams } from "react-router";

import type { SavedQuery } from "~/gen/dbselect/v1/saved_query_pb";
import { queryClient } from "~/lib/api";
import { chartsQuery } from "~/lib/charts";
import { dashboardsQuery } from "~/lib/dashboards";
import { savedQueriesQuery } from "~/lib/saved-queries";
import { fetchEngines, fetchSession, identity, rememberConnection } from "~/lib/session";
import { fetchSettings } from "~/lib/settings";
import { tableStores } from "~/table/stores";
import { closeConsole, consolesQuery } from "~/workspace/consoles";
import { ConfirmWritesHost } from "~/workspace/confirm-writes";
import { useChangedTableCount, WorkspaceContext } from "~/workspace/context";
import { Shell } from "~/workspace/shell";
import { WorkspaceStore } from "~/workspace/store";
import type { Route } from "./+types/workspace";

export async function clientLoader({ params }: Route.ClientLoaderArgs) {
  const session = await fetchSession();
  const connection = session.connections.find((c) => c.id === params.connectionId);
  if (!connection) {
    throw redirect("/");
  }
  rememberConnection(connection.id);
  // A table's pager starts on the server's page size, a tab is not drawn for a chart or a dashboard the server no
  // longer has, and none stays linked to a saved query it no longer has.
  const [, charts, dashboards, saved, { engines }] = await Promise.all([
    fetchSettings(),
    queryClient.fetchQuery(chartsQuery).catch(() => undefined),
    queryClient.fetchQuery(dashboardsQuery).catch(() => undefined),
    queryClient.fetchQuery(savedQueriesQuery).catch(() => undefined),
    fetchEngines(),
  ]);
  const traits = engines.find((t) => t.engine === connection.engine);
  return {
    connection,
    traits,
    chartIds: charts?.charts.map((c) => c.id),
    dashboardIds: dashboards?.dashboards.map((d) => d.id),
    savedIds: saved?.savedQueries.map((q) => q.id),
  };
}

/**
 * shouldRevalidate keeps the workspace as it is loaded while its tabs are moved between. A tab's query, a
 * diagram's focus or a compare's schemas, is the tab's own, and by default a change of it loads every route
 * again: the workspace would then read its tabs from storage as they were a moment ago, before the one just
 * opened was kept, and a compare whose schemas were picked again came back beside its new tab.
 */
export function shouldRevalidate({
  currentUrl,
  nextUrl,
  currentParams,
  nextParams,
  defaultShouldRevalidate,
}: ShouldRevalidateFunctionArgs) {
  const moved = currentUrl.pathname !== nextUrl.pathname || currentUrl.search !== nextUrl.search;
  return moved && currentParams.connectionId === nextParams.connectionId
    ? false
    : defaultShouldRevalidate;
}

export default function Workspace({ loaderData }: Route.ComponentProps) {
  const { connection, traits, chartIds, dashboardIds, savedIds } = loaderData;
  const store = useMemo(() => {
    const s = new WorkspaceStore(identity(connection));
    if (chartIds) {
      s.closeGone("chart", missing(chartIds));
    }
    if (dashboardIds) {
      s.closeGone("dashboard", missing(dashboardIds));
    }
    if (savedIds) {
      s.syncSaved(new Map(), missing(savedIds));
    }
    return s;
  }, [connection, chartIds, dashboardIds, savedIds]);
  const params = useParams();
  useClosingGone(
    store,
    "chart",
    useQuery(chartsQuery).data?.charts.map((c) => c.id),
    params.chartId,
  );
  useClosingGone(
    store,
    "dashboard",
    useQuery(dashboardsQuery).data?.dashboards.map((d) => d.id),
    params.dashboardId,
  );
  useSyncingSaved(store, useQuery(savedQueriesQuery).data?.savedQueries);
  const stores = tableStores(connection.id);
  const workspace = useMemo(
    () => ({ connection, traits, store, ...stores }),
    [connection, traits, store, stores],
  );

  // Pending changes live in this page's memory, so the browser asks before it is closed or reloaded.
  const unsaved = useChangedTableCount(stores) > 0;
  useEffect(() => {
    if (!unsaved) {
      return;
    }
    const ask = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener("beforeunload", ask);
    return () => window.removeEventListener("beforeunload", ask);
  }, [unsaved]);

  // A console whose tab was closed elsewhere, or never reached the server's close, holds a connection for nothing.
  const consoles = useQuery(consolesQuery(connection.id)).data;
  useEffect(() => {
    for (const id of consoles?.keys() ?? []) {
      if (store.tab(id)?.kind !== "query") {
        closeConsole(connection.id, id);
      }
    }
  }, [consoles, store, connection.id]);

  return (
    <WorkspaceContext value={workspace}>
      <ConfirmWritesHost>
        <Shell>
          <Outlet />
        </Shell>
      </ConfirmWritesHost>
    </WorkspaceContext>
  );
}

/** missing reports an id the list does not hold. */
function missing(ids: string[]): (id: string) => boolean {
  const listed = new Set(ids);
  return (id) => !listed.has(id);
}

/**
 * useSyncingSaved names each tab linked to a saved query as the query is named now, and unlinks the tab of a saved
 * query deleted while the workspace is open. Only one seen in the list and then gone is unlinked, as useClosingGone
 * closes.
 */
function useSyncingSaved(store: WorkspaceStore, listed: SavedQuery[] | undefined) {
  const seen = useRef<Set<string> | null>(null);
  useEffect(() => {
    if (listed === undefined) {
      return;
    }
    const names = new Map(listed.map((q) => [q.id, q.name]));
    const before = seen.current;
    seen.current = new Set(names.keys());
    store.syncSaved(names, (id) => before !== null && before.has(id) && !names.has(id));
  }, [listed, store]);
}

/**
 * useClosingGone closes the tab of a chart or a dashboard deleted while the workspace is open, unless it is the
 * tab shown. Only one seen in the list and then gone is closed, so one just made is never closed by a list read
 * before it.
 */
function useClosingGone(
  store: WorkspaceStore,
  kind: "chart" | "dashboard",
  listed: string[] | undefined,
  shown: string | undefined,
) {
  const seen = useRef<Set<string> | null>(null);
  const key = listed?.join(" ");
  useEffect(() => {
    if (key === undefined) {
      return;
    }
    const ids = new Set(key.split(" "));
    const before = seen.current;
    seen.current = ids;
    if (before) {
      store.closeGone(kind, (id) => before.has(id) && !ids.has(id), shown);
    }
  }, [key, store, kind, shown]);
}
