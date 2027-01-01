import { queryOptions, useQuery } from "@tanstack/react-query";
import { useNavigate } from "react-router";

import { type Connection, Engine } from "~/gen/dbselect/v1/connection_pb";
import { client, configClient, queryClient } from "./api";
import { persist, persisted } from "./persist";

// The session changes only through Connect and Disconnect, which invalidate it.
const sessionQuery = queryOptions({
  queryKey: ["session"],
  queryFn: () => client.getSession({}),
  staleTime: Infinity,
});

export function fetchSession() {
  return queryClient.ensureQueryData(sessionQuery);
}

export function useSession() {
  return useQuery(sessionQuery);
}

/** refreshSession refetches the session now, so loaders that read the cache see the change. */
export function refreshSession() {
  return queryClient.fetchQuery({ ...sessionQuery, staleTime: 0 });
}

/** useOpened lands in the workspace of a connection that has just been opened. */
export function useOpened() {
  const navigate = useNavigate();
  return async (connection: Connection | undefined) => {
    await refreshSession();
    if (connection) {
      rememberConnection(connection.id);
      await navigate(`/c/${connection.id}`, { viewTransition: true });
    }
  };
}

// Saved connections are fetched for every visit to the connect screen: another browser may have changed them.
const savedConnectionsQuery = queryOptions({
  queryKey: ["savedConnections"],
  queryFn: () => configClient.listSavedConnections({}),
  staleTime: 0,
});

export function fetchSavedConnections() {
  return queryClient.fetchQuery(savedConnectionsQuery);
}

export function useSavedConnections() {
  return useQuery(savedConnectionsQuery);
}

// The engines are what the binary was built with.
const enginesQuery = queryOptions({
  queryKey: ["engines"],
  queryFn: () => client.listEngines({}),
  staleTime: Infinity,
});

export function useEngines() {
  return useQuery(enginesQuery);
}

export function fetchEngines() {
  return queryClient.ensureQueryData(enginesQuery);
}

export function catalogQuery(connectionId: string, includeSystem: boolean) {
  return queryOptions({
    queryKey: ["catalog", connectionId, includeSystem],
    queryFn: () => client.getCatalog({ connectionId, includeSystem }),
    staleTime: Infinity,
  });
}

export function relationQuery(connectionId: string, schema: string, name: string) {
  return queryOptions({
    queryKey: ["relation", connectionId, schema, name],
    queryFn: () => client.getRelation({ connectionId, schema, name }),
    staleTime: Infinity,
  });
}

/**
 * relationDefinitionQuery reads a definition GetRelation left out (definition_deferred). Its key is under the
 * relation's, so a schema change reads it again.
 */
export function relationDefinitionQuery(connectionId: string, schema: string, name: string) {
  return queryOptions({
    queryKey: ["relation", connectionId, schema, name, "definition"],
    queryFn: () => client.getRelationDefinition({ connectionId, schema, name }),
    staleTime: Infinity,
  });
}

/** sequenceQuery reads a sequence's settings. Its key is under the relations', so a schema change reads it again. */
export function sequenceQuery(connectionId: string, schema: string, name: string) {
  return queryOptions({
    queryKey: ["relation", connectionId, "sequence", schema, name],
    queryFn: () => client.getSequence({ connectionId, schema, name }),
    staleTime: Infinity,
  });
}

/** routineQuery reads a routine with its source. Its key is under the relations', so a schema change reads it again. */
export function routineQuery(connectionId: string, schema: string, id: string) {
  return queryOptions({
    queryKey: ["relation", connectionId, "routine", schema, id],
    queryFn: () => client.getRoutine({ connectionId, schema, id }),
    staleTime: Infinity,
  });
}

export function invalidateCatalog(connectionId: string) {
  return Promise.all([
    queryClient.invalidateQueries({ queryKey: ["catalog", connectionId] }),
    queryClient.invalidateQueries({ queryKey: ["relation", connectionId] }),
    queryClient.invalidateQueries({ queryKey: ["diagram", connectionId] }),
  ]);
}

/**
 * address says where a connection goes without the SSH host it goes through. Releases to 1.2.0 kept a database's tabs
 * and history by it alone.
 */
export function address(c: Connection): string {
  // A query across connections is one a session, whichever connections it reads.
  if (c.engine === Engine.ACROSS) {
    return "across";
  }
  const files = c.files?.files ?? [];
  if (files.length > 0) {
    return `files:${files.map((f) => f.path).join("|")}`;
  }
  return c.file !== "" ? c.file : `${c.username}@${c.host}:${c.port}/${c.database}`;
}

/**
 * identity names a database the same way across sessions, so tabs can be restored for it: a file by its path, and
 * data files opened together by all of theirs. The SSH host is part of it: localhost is another server on each.
 */
export function identity(c: Connection): string {
  return c.sshHost === "" ? address(c) : `${address(c)} over ${c.sshHost}`;
}

/** place says where a connection goes: its address in words, for data files opened together their names. */
export function place(c: Connection): string {
  if (c.engine === Engine.ACROSS) {
    return "one statement over the open connections";
  }
  const files = c.files?.files ?? [];
  return files.length > 0
    ? c.file || files.map((f) => f.path.split(/[\\/]/).pop()).join(", ")
    : address(c);
}

/** label is the short name shown in the header switcher. */
export function label(c: Connection): string {
  if (c.engine === Engine.ACROSS) {
    return "Across connections";
  }
  return c.savedName || (c.file !== "" || c.files ? c.database : `${c.database} @ ${c.host}`);
}

const LAST_KEY = "dbselect.lastConnection";

export function rememberConnection(id: string): void {
  persist(LAST_KEY, id);
}

export function lastConnection(): string | null {
  return persisted(LAST_KEY);
}
