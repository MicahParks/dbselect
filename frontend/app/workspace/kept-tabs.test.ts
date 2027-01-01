import { beforeEach, describe, expect, it, vi } from "vitest";

import { keepTabs, keptTabs, leftOut, onLeftOut } from "./kept-tabs";

const ROOM = 200;
const storage = new Map<string, string>();

beforeEach(() => {
  storage.clear();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => {
      if (value.length > ROOM) {
        throw new DOMException("full", "QuotaExceededError");
      }
      storage.set(key, value);
    },
    removeItem: (key: string) => storage.delete(key),
  });
});

const tab = (id: string, length: number) => ({ id, sql: "x".repeat(length) });
const stored = (key: string) =>
  (JSON.parse(storage.get(key) ?? "{}") as { tabs: { id: string }[] }).tabs.map((t) => t.id);

describe("keepTabs", () => {
  it("keeps the other tabs where one has no room, and says so once", () => {
    const told = vi.fn();
    onLeftOut(told);
    const state = { tabs: [tab("a", 10), tab("big", 500), tab("b", 20)], counter: 3 };
    keepTabs("one", state);
    keepTabs("one", { ...state, tabs: [...state.tabs, tab("c", 5)] });

    expect(stored("one")).toEqual(["a", "b", "c"]);
    expect(told).toHaveBeenCalledTimes(1);
    expect(told.mock.calls[0]?.[0]).toEqual([state.tabs[1]]);
    expect(leftOut()).toBe(true);
    expect((keptTabs("one") as typeof state).tabs.map((t) => t.id)).toEqual(["a", "big", "b", "c"]);

    keepTabs("one", { tabs: [tab("a", 10)], counter: 4 });
    expect(leftOut()).toBe(false);
    expect(keptTabs("one")).toEqual({ tabs: [tab("a", 10)], counter: 4 });
  });

  it("gives nothing for a key that holds nothing", () => {
    expect(keptTabs("other")).toBeNull();
  });
});
