import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useRef } from "react";
import { Outlet, redirect, type ShouldRevalidateFunctionArgs, useParams } from "react-router";

import { acrossTraits, isAcross } from "~/across/model";
import { notify } from "~/components/toast";
import { isFiles } from "~/files/model";
import type { ListSavedQueriesResponse } from "~/gen/dbselect/v1/saved_query_service_pb";
import { queryClient } from "~/lib/api";
import { chartsQuery } from "~/lib/charts";
import { dashboardsQuery } from "~/lib/dashboards";
import { fileName, isFileId, movedIds } from "~/lib/folder";
import { savedQueriesQuery } from "~/lib/saved-queries";
import {
  fetchEngines,
  fetchSavedConnections,
  fetchSession,
  identity,
  rememberConnection,
} from "~/lib/session";
import { fetchSettings } from "~/lib/settings";
import { countOf, formatBytes } from "~/lib/text";
import { tableStores } from "~/table/stores";
import { adopt } from "~/workspace/adopt";
import { closeConsole, consolesQuery } from "~/workspace/consoles";
import { ConfirmWritesHost } from "~/workspace/confirm-writes";
import { WorkspaceContext } from "~/workspace/context";
import { Shell } from "~/workspace/shell";
import { onLeftOut } from "~/workspace/kept-tabs";
import { type Tab, tabTitle, WorkspaceStore } from "~/workspace/store";
import type { Route } from "./+types/workspace";

export async function clientLoader({ params }: Route.ClientLoaderArgs) {
  const session = await fetchSession();
  const connection = session.connections.find((c) => c.id === params.connectionId);
  if (!connection) {
    throw redirect("/");
  }
  rememberConnection(connection.id);
  await adopt(
    connection,
    session.connections,
    async () => (await fetchSavedConnections()).connections,
  );
  // A table's pager starts on the server's page size, a tab is not drawn for a chart or a dashboard the server no
  // longer has, and none stays linked to a saved query it no longer has.
  const [, charts, dashboards, saved, { engines }] = await Promise.all([
    fetchSettings(),
    queryClient.fetchQuery(chartsQuery).catch(() => undefined),
    queryClient.fetchQuery(dashboardsQuery).catch(() => undefined),
    queryClient.fetchQuery(savedQueriesQuery).catch(() => undefined),
    fetchEngines(),
  ]);
  // The query across connections is no engine of the server's list: its traits are the window's.
  const traits = isAcross(connection)
    ? acrossTraits
    : engines.find((t) => t.engine === connection.engine);
  return {
    connection,
    traits,
    charts: charts && { ids: charts.charts.map((c) => c.id), missing: charts.folderMissing },
    dashboards: dashboards && {
      ids: dashboards.dashboards.map((d) => d.id),
      missing: dashboards.folderMissing,
    },
    saved: saved && { ids: saved.savedQueries.map((q) => q.id), missing: saved.folderMissing },
  };
}

onLeftOut<Tab>((left, bytes) => {
  const [only] = left;
  const which = left.length === 1 && only ? tabTitle(only) : countOf(left.length, "tab");
  const are = left.length === 1 ? ["is", "it", "goes"] : ["are", "them", "go"];
  notify(
    `${which} (${formatBytes(bytes)}) ${are[0]} too large to be kept with your other tabs, and ${are[2]} when dbSelect closes. Save ${are[1]} to keep ${are[1]}.`,
    "warning",
    15_000,
  );
});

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
  const { connection, traits, charts, dashboards, saved } = loaderData;
  const kept = useRef<{ id: string; store: WorkspaceStore } | null>(null);
  const store = useMemo(() => {
    // Data files are added and closed while their connection is open, and its tabs stay.
    const before = isFiles(connection) ? kept.current : null;
    const s =
      before?.id === connection.id
        ? before.store.renamed(identity(connection))
        : new WorkspaceStore(identity(connection));
    kept.current = { id: connection.id, store: s };
    for (const [from, to] of movedIds()) {
      const kinds = [
        ["query", saved],
        ["chart", charts],
        ["dashboard", dashboards],
      ] as const;
      for (const [kind, listed] of kinds) {
        if (listed?.ids.includes(to) && !listed.ids.includes(from)) {
          s.moved(kind, from, to);
        }
      }
    }
    if (charts) {
      s.closeGone("chart", gone(charts));
    }
    if (dashboards) {
      s.closeGone("dashboard", gone(dashboards));
    }
    if (saved) {
      s.syncSaved(new Map(), gone(saved));
    }
    return s;
  }, [connection, charts, dashboards, saved]);
  const params = useParams();
  useClosingGone(
    store,
    "chart",
    useQuery({
      ...chartsQuery,
      select: (data) => ({ ids: data.charts.map((c) => c.id), missing: data.folderMissing }),
    }).data,
    params.chartId,
  );
  useClosingGone(
    store,
    "dashboard",
    useQuery({
      ...dashboardsQuery,
      select: (data) => ({ ids: data.dashboards.map((d) => d.id), missing: data.folderMissing }),
    }).data,
    params.dashboardId,
  );
  useSyncingSaved(store, useQuery(savedQueriesQuery).data);
  const stores = tableStores(connection.id);
  const workspace = useMemo(
    () => ({ connection, traits, store, ...stores }),
    [connection, traits, store, stores],
  );

  // What was typed last waits to be written. Captured, it runs before the window asks what cannot be kept.
  useEffect(() => {
    window.addEventListener("beforeunload", store.save, true);
    return () => window.removeEventListener("beforeunload", store.save, true);
  }, [store]);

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

/** Listed is the ids of a list. missing is a folder that could not be read: what it holds is not listed, nor gone. */
interface Listed {
  ids: string[];
  missing: boolean;
}

/** gone reports an id the list does not hold and would. */
function gone({ ids, missing }: Listed): (id: string) => boolean {
  const listed = new Set(ids);
  return (id) => !listed.has(id) && !(missing && isFileId(id));
}

/**
 * useSyncingSaved names each tab linked to a saved query as the query is named now, and unlinks the tab of a saved
 * query deleted while the workspace is open. A tab linked to a file follows the file's text. Only one seen in the list
 * and then gone is unlinked, as useClosingGone closes.
 */
function useSyncingSaved(store: WorkspaceStore, listed: ListSavedQueriesResponse | undefined) {
  const seen = useRef<Set<string> | null>(null);
  useEffect(() => {
    if (listed === undefined) {
      return;
    }
    const names = new Map(listed.savedQueries.map((q) => [q.id, q.name]));
    if (listed.folderMissing) {
      store.syncSaved(names, () => false);
      return;
    }
    const before = seen.current;
    seen.current = new Set(names.keys());
    store.syncSaved(names, (id) => before !== null && before.has(id) && !names.has(id));
    for (const path of store.syncFiles(listed.savedQueries.filter((q) => q.file))) {
      notify(`${fileName(path)} changed on disk and was read again.`, "neutral");
    }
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
  listed: Listed | undefined,
  shown: string | undefined,
) {
  const seen = useRef<Set<string> | null>(null);
  // While the folder is missing nothing is taken for gone, and what was seen stays seen.
  const key = listed?.missing ? undefined : listed?.ids.join("\n");
  useEffect(() => {
    if (key === undefined) {
      return;
    }
    const ids = new Set(key.split("\n"));
    const before = seen.current;
    seen.current = ids;
    if (before) {
      store.closeGone(kind, (id) => before.has(id) && !ids.has(id), shown);
    }
  }, [key, store, kind, shown]);
}
