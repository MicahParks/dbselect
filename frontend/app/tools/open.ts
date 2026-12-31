import { useSyncExternalStore } from "react";

import { listenerSet } from "~/lib/listeners";
import type { Documented } from "./document";
import type { Statement } from "./export";
import type { Table } from "./model";

/**
 * Asked is which of the dialogs is open: for a dump the tables it starts on, none being the whole database, for an
 * export the statement whose rows it writes, and for a document the schemas and tables it starts on.
 */
type Asked =
  | { kind: "dump"; tables: Table[] }
  | { kind: "restore" }
  | { kind: "export"; statement: Statement }
  | { kind: "document"; documented: Documented }
  | { kind: "dbml"; schema: string }
  | { kind: "snapshot"; snapped: Snapped };

/** Snapped is the schema a snapshot is saved of. */
export interface Snapped {
  schema: string;
  /** connectionId is another connection's, a compare's source; the workspace's own where it is unset. */
  connectionId?: string;
  /** choice offers the connection's other schemas too. */
  choice?: boolean;
  /** onSaved goes on once the file holds the schema. */
  onSaved?: () => void;
}

export type DialogKind = Asked["kind"];

/** Opening is what the workspace's tool dialogs show: each opening starts its form afresh, counted by round. */
interface Opening {
  asked: Asked | null;
  round: number;
}

let opening: Opening = { asked: null, round: 0 };
const listeners = listenerSet();

function set(asked: Asked | null) {
  opening = { asked, round: asked ? opening.round + 1 : opening.round };
  listeners.notify();
}

/** openDump opens the workspace's Dump dialog, on the tables named or on the whole database. */
export function openDump(tables: Table[] = []) {
  set({ kind: "dump", tables });
}

/** openRestore opens the workspace's Restore dialog. */
export function openRestore() {
  set({ kind: "restore" });
}

/**
 * openExport opens the workspace's Export all rows to file dialog on a statement, which the binary runs again on a
 * connection of its own, writing every row to a file.
 */
export function openExport(statement: Statement) {
  set({ kind: "export", statement });
}

/** openDocument opens the workspace's Document schema dialog on the schemas and tables named. */
export function openDocument(documented: Documented) {
  set({ kind: "document", documented });
}

/** openDbml opens the workspace's Export as DBML dialog on a schema. */
export function openDbml(schema: string) {
  set({ kind: "dbml", schema });
}

/** openSnapshot opens the workspace's Save a snapshot dialog on a schema. */
export function openSnapshot(snapped: Snapped) {
  set({ kind: "snapshot", snapped });
}

/** closeToolDialog closes whichever dialog is open, or the one of a kind alone: a dialog closing closes only itself. */
export function closeToolDialog(kind?: DialogKind) {
  if (opening.asked && (kind === undefined || opening.asked.kind === kind)) {
    set(null);
  }
}

export function useToolDialog(): Opening {
  return useSyncExternalStore(
    listeners.subscribe,
    () => opening,
    () => opening,
  );
}
