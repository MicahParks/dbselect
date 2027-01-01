import { useSyncExternalStore } from "react";

import { listenerSet } from "~/lib/listeners";
import { persist, persisted } from "~/lib/persist";

/** DebugOptions are how a run is started, kept from one to the next. */
export interface DebugOptions {
  /** stopAtStart stops on the routine's first line, whatever the breakpoints. */
  stopAtStart: boolean;
  /** stopOnExceptions stops at each exception as it is raised, where the engine can. */
  stopOnExceptions: boolean;
}

const KEY = "dbselect.debugOptions";
const listeners = listenerSet();
let options: DebugOptions | undefined;

function load(): DebugOptions {
  if (!options) {
    let kept: Partial<DebugOptions> = {};
    try {
      kept = (JSON.parse(persisted(KEY) ?? "{}") ?? {}) as Partial<DebugOptions>;
    } catch {
      // Unreadable options start over.
    }
    options = {
      stopAtStart: kept.stopAtStart === true,
      stopOnExceptions: kept.stopOnExceptions === true,
    };
  }
  return options;
}

export function setDebugOptions(patch: Partial<DebugOptions>): void {
  options = { ...load(), ...patch };
  persist(KEY, JSON.stringify(options));
  listeners.notify();
}

export function useDebugOptions(): DebugOptions {
  return useSyncExternalStore(listeners.subscribe, load, load);
}
