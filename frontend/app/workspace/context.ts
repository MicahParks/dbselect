import { createContext, useContext, useSyncExternalStore } from "react";

import type { Connection, EngineTraits } from "~/gen/dbselect/v1/connection_pb";
import { speaksSql } from "~/lib/engine";
import { useChangedTables } from "~/table/store";
import type { TableStores } from "~/table/stores";
import type { WorkspaceStore } from "./store";

/** Workspace is one open connection, its tabs, and what is pending for its tables' rows and structure. */
export interface Workspace extends TableStores {
  connection: Connection;
  /** traits are what the server says of the connection's engine. */
  traits: EngineTraits | undefined;
  store: WorkspaceStore;
}

export const WorkspaceContext = createContext<Workspace | null>(null);

export function useWorkspace(): Workspace {
  const ws = useContext(WorkspaceContext);
  if (!ws) {
    throw new Error("useWorkspace outside of a workspace route");
  }
  return ws;
}

/** useUnit is the word for what the connection's editor runs: a statement of SQL, else a command. */
export function useUnit(): string {
  return speaksSql(useWorkspace().connection.engine) ? "statement" : "command";
}

/** useChangedTableCount is how many tables hold pending changes, to their rows or their structure. */
export function useChangedTableCount({ design, pending, structure }: TableStores): number {
  const designed = useSyncExternalStore(design.subscribe, design.tableCount);
  return designed + new Set([...useChangedTables(pending), ...useChangedTables(structure)]).size;
}
