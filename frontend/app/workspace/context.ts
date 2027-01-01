import { createContext, useContext, useSyncExternalStore } from "react";

import { type Connection, Engine, type EngineTraits } from "~/gen/dbselect/v1/connection_pb";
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

/** Speaks is whose SQL a text is, and the dialect it is colored in. */
export interface Speaks {
  engine: Engine;
  dialect: string;
}

/** SpeaksContext says it where no workspace is around the text: beside two files of a compare. */
export const SpeaksContext = createContext<Speaks>({ engine: Engine.UNSPECIFIED, dialect: "" });

export function useSpeaks(): Speaks {
  const ws = useContext(WorkspaceContext);
  const said = useContext(SpeaksContext);
  return ws ? { engine: ws.connection.engine, dialect: ws.traits?.editorDialect ?? "" } : said;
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
