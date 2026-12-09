import { useSyncExternalStore } from "react";

import { listenerSet } from "~/lib/listeners";
import { formatCount } from "~/lib/text";

export function tableId(schema: string, name: string): string {
  return JSON.stringify([schema, name]);
}

export function changesLabel(count: number): string {
  return `${formatCount(count)} pending ${count === 1 ? "change" : "changes"}`;
}

/** withEntry is a copy of a map with key set to value, or without key where value is undefined. */
export function withEntry<K, V>(map: ReadonlyMap<K, V>, key: K, value: V | undefined): Map<K, V> {
  const next = new Map(map);
  if (value === undefined) {
    next.delete(key);
  } else {
    next.set(key, value);
  }
  return next;
}

/** Refused is a change the database refused after some before it were applied, on an engine that keeps those. */
export class Refused extends Error {
  constructor(
    readonly applied: number,
    readonly of: number,
    readonly error: unknown,
  ) {
    super("a change was refused");
  }
}

/**
 * applyEach sends each change alone, for an engine that keeps what each request applies, and settles each once it
 * is applied, so what is pending is always what is not: a refusal stops there, as Refused, the rest still waiting.
 */
export async function applyEach<T>(
  steps: readonly T[],
  send: (step: T) => Promise<unknown>,
  settle: (step: T) => void,
): Promise<number> {
  for (const [applied, step] of steps.entries()) {
    try {
      await send(step);
    } catch (error) {
      throw new Refused(applied, steps.length, error);
    }
    settle(step);
  }
  return steps.length;
}

/**
 * TableStore holds what is pending for each table of one connection, in memory only. A table's changes are never
 * altered: each change puts a new value in their place, which is what a screen subscribes to.
 */
export class TableStore<T> {
  private tables = new Map<string, T>();
  private changed: readonly string[] = [];
  private listeners = listenerSet();

  constructor(
    private readonly none: T,
    private readonly size: (changes: T) => number,
  ) {}

  subscribe = this.listeners.subscribe;

  changes(table: string): T {
    return this.tables.get(table) ?? this.none;
  }

  /** changedTables lists the tables that hold a pending change. */
  changedTables = (): readonly string[] => this.changed;

  /** count is the pending changes of one table, or of every table. */
  count(table?: string): number {
    if (table !== undefined) {
      return this.size(this.changes(table));
    }
    let n = 0;
    for (const changes of this.tables.values()) {
      n += this.size(changes);
    }
    return n;
  }

  discard(table: string) {
    this.put(table, this.none);
  }

  protected put(table: string, next: T) {
    if (this.size(next) === 0) {
      this.tables.delete(table);
    } else {
      this.tables.set(table, next);
    }
    this.changed = [...this.tables.keys()];
    this.listeners.notify();
  }
}

export function useChanges<T>(store: TableStore<T>, table: string): T {
  return useSyncExternalStore(store.subscribe, () => store.changes(table));
}

export function useChangedTables<T>(store: TableStore<T>): readonly string[] {
  return useSyncExternalStore(store.subscribe, store.changedTables);
}
