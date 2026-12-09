import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { clearHistory, pushHistory, type HistoryEntry } from "./history";

let storage: Map<string, string>;

beforeEach(() => {
  storage = new Map();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => storage.set(key, value),
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

function entry(sql: string, at = 0): HistoryEntry {
  return { sql, at, ok: true, durationMs: 1 };
}

function saved(identity: string): HistoryEntry[] {
  return JSON.parse(storage.get(`dbselect.history.${identity}`) ?? "null");
}

// The module caches each identity's history once read, so every test uses its own.
describe("history", () => {
  it("puts the newest first and reruns of the latest statement in its place", () => {
    pushHistory("rerun", entry("SELECT 1", 1));
    pushHistory("rerun", entry("SELECT 2", 2));
    pushHistory("rerun", entry("SELECT 2", 3));
    pushHistory("rerun", entry("SELECT 1", 4));
    expect(saved("rerun").map((e) => [e.sql, e.at])).toEqual([
      ["SELECT 1", 4],
      ["SELECT 2", 3],
      ["SELECT 1", 1],
    ]);
  });

  it("keeps the newest 200", () => {
    for (let i = 0; i < 205; i++) {
      pushHistory("full", entry(`SELECT ${i}`));
    }
    const entries = saved("full");
    expect(entries).toHaveLength(200);
    expect([entries[0]!.sql, entries[199]!.sql]).toEqual(["SELECT 204", "SELECT 5"]);
  });

  it("keeps each identity apart and clears one", () => {
    pushHistory("a", entry("SELECT 'a'"));
    pushHistory("b", entry("SELECT 'b'"));
    clearHistory("a");
    expect(saved("a")).toEqual([]);
    expect(saved("b").map((e) => e.sql)).toEqual(["SELECT 'b'"]);
  });

  it("drops saved entries it cannot read", () => {
    storage.set(
      "dbselect.history.stored",
      JSON.stringify([entry("SELECT 1"), { sql: 1, at: 0 }, null, "SELECT 2", { sql: "x" }]),
    );
    pushHistory("stored", entry("SELECT 3"));
    expect(saved("stored").map((e) => e.sql)).toEqual(["SELECT 3", "SELECT 1"]);
  });

  it("starts over from saved history that is not JSON", () => {
    storage.set("dbselect.history.garbled", "[");
    pushHistory("garbled", entry("SELECT 1"));
    expect(saved("garbled").map((e) => e.sql)).toEqual(["SELECT 1"]);
  });
});
