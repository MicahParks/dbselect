import { queryOptions, useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { useNavigate } from "react-router";

import { notify } from "~/components/toast";
import { openLetters, savedLetters } from "~/files/letters";
import type { Engine } from "~/gen/dbselect/v1/connection_pb";
import { client, errorMessage, queryClient } from "~/lib/api";
import { engineMark } from "~/lib/engine";
import {
  catalogQuery,
  invalidateCatalog,
  refreshSession,
  rememberConnection,
  useSavedConnections,
  useSession,
} from "~/lib/session";
import { type Listed, listedOf } from "./model";

/** CARRIED_KEY holds a statement on its way to the query across connections, which opens it in a new tab. */
const CARRIED_KEY = "dbselect.acrossCarried";

/** carried takes the statement that was on its way, once. */
export function carried(): string | null {
  try {
    const sql = sessionStorage.getItem(CARRIED_KEY);
    sessionStorage.removeItem(CARRIED_KEY);
    return sql;
  } catch {
    return null;
  }
}

/**
 * useOpenAcross opens the query across connections, the session's one, and lands in it. sql is a statement to start
 * a new tab there with.
 */
export function useOpenAcross(): { open: (sql?: string) => void; opening: boolean } {
  const navigate = useNavigate();
  const opening = useMutation({
    mutationFn: async (sql: string | undefined) => {
      const { connection } = await client.openAcross({});
      await refreshSession();
      return { connection, sql };
    },
    onSuccess: async ({ connection, sql }) => {
      if (!connection) {
        return;
      }
      if (sql !== undefined) {
        try {
          sessionStorage.setItem(CARRIED_KEY, sql);
        } catch {
          // Without storage the tab opens empty.
        }
      }
      rememberConnection(connection.id);
      await navigate(`/c/${connection.id}`, { viewTransition: true });
    },
    onError: (err) => notify(errorMessage(err), "danger", 6000),
  });
  return { open: (sql) => opening.mutate(sql), opening: opening.isPending };
}

/**
 * sourcesQuery lists the connections a statement may name. Its key holds what is open and what is saved, so it is
 * read again when either changes.
 */
function sourcesQuery(stamp: string, enabled: boolean) {
  return queryOptions({
    queryKey: ["acrossSources", stamp],
    queryFn: async () => (await client.listAcrossSources({})).sources,
    staleTime: 30_000,
    enabled,
  });
}

/** useStamp says which connections are open and saved, in one string that changes when they do. */
export function useStamp(): string {
  const open = useSession().data?.connections ?? [];
  const saved = useSavedConnections().data?.connections ?? [];
  return `${open.map((c) => c.id).join(",")}|${saved.map((c) => `${c.name}:${c.engine}`).join(",")}`;
}

/** useSources are the connections a query across connections may name: the open ones, then the saved. */
export function useSources(enabled = true) {
  return useQuery(sourcesQuery(useStamp(), enabled));
}

/** refreshSources reads the connections again, and the tables of the query across them where it is open. */
export function refreshSources(connectionId?: string) {
  return Promise.all([
    queryClient.invalidateQueries({ queryKey: ["acrossSources"] }),
    connectionId === undefined ? undefined : invalidateCatalog(connectionId),
  ]);
}

/** stamps are what was open and saved when each query across connections last read its tables. */
const stamps = new Map<string, string>();

/**
 * useListed is each open connection a statement may name beside its tables, as the query across them at
 * connectionId lists them. Nothing while connectionId is undefined.
 */
export function useListed(connectionId: string | undefined): Listed[] {
  const stamp = useStamp();
  // The tables are the open connections': they are read again when one opens or closes.
  useEffect(() => {
    if (connectionId === undefined) {
      return;
    }
    const last = stamps.get(connectionId);
    stamps.set(connectionId, stamp);
    if (last !== undefined && last !== stamp) {
      void invalidateCatalog(connectionId);
    }
  }, [connectionId, stamp]);
  const sources = useSources(connectionId !== undefined).data;
  const catalog = useQuery({
    ...catalogQuery(connectionId ?? "", false),
    enabled: connectionId !== undefined,
  }).data;
  return useMemo(
    () => (connectionId === undefined || !sources ? [] : listedOf(sources, catalog?.schemas)),
    [connectionId, sources, catalog],
  );
}

/** useLetters are the open and saved connections' two letters, which say what kind of file a connection to files is. */
export function useLetters(): (source: {
  connectionId: string;
  name: string;
  engine: Engine;
}) => string {
  const open = useSession().data?.connections;
  const saved = useSavedConnections().data?.connections;
  return useMemo(() => {
    const byId = new Map((open ?? []).map((c) => [c.id, openLetters(c)]));
    const byName = new Map((saved ?? []).map((c) => [c.name, savedLetters(c)]));
    return ({ connectionId, name, engine }) =>
      byId.get(connectionId) ?? byName.get(name) ?? engineMark(engine);
  }, [open, saved]);
}

/** useColors are the open and saved connections' colors by name, for the marks a connection carries everywhere. */
export function useColors(): (source: { connectionId: string; name: string }) => string {
  const open = useSession().data?.connections;
  const saved = useSavedConnections().data?.connections;
  return useMemo(() => {
    const byId = new Map((open ?? []).map((c) => [c.id, c.color]));
    const byName = new Map((saved ?? []).map((c) => [c.name, c.color]));
    return ({ connectionId, name }) => byId.get(connectionId) ?? byName.get(name) ?? "";
  }, [open, saved]);
}
