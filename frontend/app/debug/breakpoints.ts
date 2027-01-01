import { useSyncExternalStore } from "react";

import type { DebugBreakpoint } from "~/gen/dbselect/v1/debug_pb";
import { listenerSet } from "~/lib/listeners";
import { persist, persisted } from "~/lib/persist";
import {
  answered,
  type Condition,
  type Point,
  relined,
  toggled,
  type UnitRef,
  unitKey,
} from "./model";

const listeners = listenerSet();
const cache = new Map<string, Point[]>();
// A unit's breakpoints as they stood before its source was typed over, to go back to when the edit is discarded.
const held = new Map<string, Point[]>();
const none: Point[] = [];

function storageKey(identity: string): string {
  return `dbselect.breakpoints.${identity}`;
}

function isPoint(p: unknown): p is Point {
  const point = p as Point | null;
  const unit = point?.unit;
  return (
    typeof point?.id === "string" &&
    Number.isInteger(point.line) &&
    point.line > 0 &&
    typeof point.disabled === "boolean" &&
    typeof unit?.schema === "string" &&
    typeof unit.id === "string" &&
    typeof unit.name === "string" &&
    typeof unit.kind === "number" &&
    typeof unit.part === "number"
  );
}

function load(identity: string): Point[] {
  const cached = cache.get(identity);
  if (cached) {
    return cached;
  }
  let points: Point[] = none;
  try {
    const parsed: unknown = JSON.parse(persisted(storageKey(identity)) ?? "[]");
    if (Array.isArray(parsed)) {
      // One that waited for a run's next stop waits for none now.
      points = parsed
        .filter(isPoint)
        .map((p) => (p.said?.state === "pending" ? { ...p, said: undefined } : p));
    }
  } catch {
    // Unreadable breakpoints start over.
  }
  cache.set(identity, points);
  return points;
}

function save(identity: string, points: Point[]): void {
  if (points === cache.get(identity)) {
    return;
  }
  cache.set(identity, points);
  persist(storageKey(identity), points.length === 0 ? null : JSON.stringify(points));
  listeners.notify();
}

/**
 * breakpoints are the breakpoints kept for a database, by its identity: set in a routine's gutter, sent to every run
 * on it, and there again when the app is opened next.
 */
export const breakpoints = {
  all: load,
  subscribe: listeners.subscribe,

  /** toggle sets or removes the breakpoint of a line, and answers what to say of it. */
  toggle(
    identity: string,
    unit: UnitRef,
    line: number,
    breakable: readonly number[] | undefined,
  ): string {
    const next = toggled(load(identity), unit, line, breakable, crypto.randomUUID());
    save(identity, next.points);
    return next.said;
  },

  setDisabled(identity: string, id: string, disabled: boolean): void {
    save(
      identity,
      load(identity).map((p) => (p.id === id ? { ...p, disabled, said: undefined } : p)),
    );
  },

  /** setCondition gives a breakpoint what must hold for it to stop, or with none has it stop each time. */
  setCondition(identity: string, id: string, condition: Condition | undefined): void {
    save(
      identity,
      load(identity).map((p) => (p.id === id ? { ...p, condition } : p)),
    );
  },

  remove(identity: string, id: string): void {
    save(
      identity,
      load(identity).filter((p) => p.id !== id),
    );
  },

  /** reline follows an edit of a unit's source: each breakpoint stays with its line. */
  reline(identity: string, unit: UnitRef, lines: ReadonlyMap<string, number>): void {
    const key = unitKey(unit);
    const now = load(identity);
    if (now.some((p) => unitKey(p.unit) === key && lines.get(p.id) !== p.line)) {
      save(identity, relined(now, key, lines));
    }
  },

  /** answered takes what a run says became of each. */
  answered(identity: string, answers: readonly DebugBreakpoint[]): void {
    const now = load(identity);
    const next = answered(now, answers);
    if (next.some((p, i) => p !== now[i])) {
      save(identity, next);
    }
  },

  /** hold remembers a unit's breakpoints as its source is first typed over. */
  hold(identity: string, unit: UnitRef): void {
    const key = `${identity}\n${unitKey(unit)}`;
    if (!held.has(key)) {
      held.set(
        key,
        load(identity).filter((p) => unitKey(p.unit) === unitKey(unit)),
      );
    }
  },

  /** settle keeps them where the edit left them: the edit was saved. restore puts them back: it was discarded. */
  settle(identity: string, unit: UnitRef): void {
    held.delete(`${identity}\n${unitKey(unit)}`);
  },

  restore(identity: string, unit: UnitRef): void {
    const key = `${identity}\n${unitKey(unit)}`;
    const before = held.get(key);
    held.delete(key);
    if (before) {
      const others = load(identity).filter((p) => unitKey(p.unit) !== unitKey(unit));
      save(
        identity,
        [...others, ...before].sort(
          (a, b) => a.unit.name.localeCompare(b.unit.name) || a.line - b.line,
        ),
      );
    }
  },
};

/** useBreakpoints follows the breakpoints kept for a database. */
export function useBreakpoints(identity: string): Point[] {
  return useSyncExternalStore(
    listeners.subscribe,
    () => load(identity),
    () => none,
  );
}
