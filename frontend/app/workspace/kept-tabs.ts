import { persist, persisted } from "~/lib/persist";

interface Sized {
  id: string;
}

interface Tabs<T extends Sized> {
  tabs: T[];
  counter: number;
}

/** whole holds in memory, by its key, the tabs that the browser's storage had no room for all of. */
const whole = new Map<string, Tabs<Sized>>();
const told = new Set<string>();
let tell: (left: readonly Sized[], bytes: number) => void = () => {};

/** onLeftOut is told of the tabs that storage has no room for, once each, with their size. */
export function onLeftOut<T extends Sized>(listener: (left: readonly T[], bytes: number) => void) {
  tell = listener as typeof tell;
}

/** leftOut reports a tab that would be lost with the window. */
export function leftOut(): boolean {
  return whole.size > 0;
}

/** keptTabs is what was kept under key: whole in memory where storage had no room for it, else storage's. */
export function keptTabs(key: string): unknown {
  return whole.get(key) ?? JSON.parse(persisted(key) ?? "null");
}

/**
 * keepTabs writes a connection's tabs to storage. They are one value there, so where it has no room for them all the
 * largest are left out, until the rest fits.
 */
export function keepTabs<T extends Sized>(key: string, state: Tabs<T>): void {
  const left: T[] = [];
  const sizes = new Map<T, number>();
  const size = (tab: T) => {
    const n = sizes.get(tab) ?? JSON.stringify(tab).length;
    sizes.set(tab, n);
    return n;
  };
  let { tabs } = state;
  while (!persist(key, JSON.stringify({ ...state, tabs })) && tabs.length > 0) {
    const largest = tabs.reduce((a, b) => (size(b) > size(a) ? b : a));
    left.push(largest);
    tabs = tabs.filter((tab) => tab !== largest);
  }
  if (left.length === 0) {
    whole.delete(key);
    return;
  }
  whole.set(key, state);
  const unsaid = left.filter((tab) => !told.has(key + tab.id));
  if (unsaid.length > 0) {
    unsaid.forEach((tab) => told.add(key + tab.id));
    tell(
      unsaid,
      unsaid.reduce((n, tab) => n + size(tab), 0),
    );
  }
}
