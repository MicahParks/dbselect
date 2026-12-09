/**
 * ListenerSet is who follows a module's own state through useSyncExternalStore: subscribe is the hook's first
 * argument, and notify redraws each follower once the state has changed.
 */
export interface ListenerSet {
  subscribe(listener: () => void): () => void;
  notify(): void;
}

export function listenerSet(): ListenerSet {
  const listeners = new Set<() => void>();
  return {
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    notify() {
      for (const listener of listeners) listener();
    },
  };
}
