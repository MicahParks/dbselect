import { useSyncExternalStore } from "react";

import { listenerSet } from "~/lib/listeners";
import type { Table } from "./model";

/** Asked is which of the two dialogs is open, and for a dump the tables it starts on: none is the whole database. */
type Asked = { kind: "dump"; tables: Table[] } | { kind: "restore" };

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

/** closeToolDialog closes whichever dialog is open, or the one of a kind alone: a dialog closing closes only itself. */
export function closeToolDialog(kind?: Asked["kind"]) {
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
