import { useSyncExternalStore } from "react";

import { listenerSet } from "~/lib/listeners";
import { persist, persisted } from "~/lib/persist";

export interface HistoryEntry {
  sql: string;
  at: number;
  ok: boolean;
  durationMs: number;
  /** on is how many databases it ran on, where that is more than the connection's own. */
  on?: number;
}

const MAX = 200;
const listeners = listenerSet();
const cache = new Map<string, HistoryEntry[]>();

export function historyKey(identity: string): string {
  return `dbselect.history.${identity}`;
}

function loadHistory(identity: string): HistoryEntry[] {
  const cached = cache.get(identity);
  if (cached) {
    return cached;
  }
  let entries: HistoryEntry[] = [];
  try {
    const parsed: unknown = JSON.parse(persisted(historyKey(identity)) ?? "[]");
    if (Array.isArray(parsed)) {
      entries = parsed.filter(
        (e): e is HistoryEntry =>
          typeof e === "object" &&
          e !== null &&
          typeof (e as HistoryEntry).sql === "string" &&
          typeof (e as HistoryEntry).at === "number",
      );
    }
  } catch {
    // Unreadable history starts over.
  }
  cache.set(identity, entries);
  return entries;
}

function save(identity: string, entries: HistoryEntry[]): void {
  cache.set(identity, entries);
  persist(historyKey(identity), JSON.stringify(entries));
  listeners.notify();
}

/** pushHistory prepends an entry; rerunning the latest statement updates it in place. */
export function pushHistory(identity: string, entry: HistoryEntry): void {
  const current = loadHistory(identity);
  const rest = current[0]?.sql === entry.sql ? current.slice(1) : current;
  save(identity, [entry, ...rest].slice(0, MAX));
}

export function clearHistory(identity: string): void {
  save(identity, []);
}

export function useHistory(identity: string): HistoryEntry[] {
  return useSyncExternalStore(
    listeners.subscribe,
    () => loadHistory(identity),
    () => [],
  );
}
