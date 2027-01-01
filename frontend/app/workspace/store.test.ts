import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { parametersOf, setParameter } from "./parameters";
import { tabPlace } from "./tab-place";
import {
  comparisonOf,
  compareHref,
  tabHref,
  tabShown,
  tabTitle,
  typedSince,
  WorkspaceStore,
  type Tab,
} from "./store";

let storage: Map<string, string>;

beforeEach(() => {
  storage = new Map();
  vi.useFakeTimers();
  vi.stubGlobal("window", globalThis);
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => storage.set(key, value),
  });
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("WorkspaceStore", () => {
  it("knows what was typed in a routine since a save of it was sent", () => {
    const store = new WorkspaceStore("db");
    const { id } = store.openRoutine("shop", "price()");
    store.draftRoutine(id, "source", { text: "sent", from: "was" });
    expect(typedSince(store.tab(id), "source", "sent")).toBeUndefined();
    store.draftRoutine(id, "source", { text: "sent and more", from: "was" });
    expect(typedSince(store.tab(id), "source", "sent")).toBe("sent and more");
    expect(typedSince(store.tab(id), "body", "sent")).toBeUndefined();
    store.close(id);
    expect(typedSince(store.tab(id), "source", "sent")).toBeUndefined();
  });

  it("opens a schema's diagram once, and keeps it across a reload", () => {
    const store = new WorkspaceStore("db");
    const tab = store.openDiagram("shop");
    expect(store.openDiagram("shop")).toBe(tab);
    expect([tabTitle(tab), tabHref("c1", tab)]).toEqual(["shop diagram", "/c/c1/er/shop"]);
    vi.runAllTimers();
    expect(new WorkspaceStore("db").snapshot()).toEqual([tab]);
  });

  it("opens a compare once a pair of schemas, and puts one picked again in the place of the one it was", () => {
    const store = new WorkspaceStore("db");
    const unpicked = store.openCompare({ source: "", sourceSchema: "", targetSchema: "live" }, "");
    store.newQueryTab();
    const picked = store.openCompare(
      { source: "", sourceSchema: "next", targetSchema: "live" },
      "",
      unpicked.id,
    );
    expect(store.openCompare(picked, "")).toBe(picked);
    expect(store.snapshot().map(tabTitle)).toEqual(["next → live", "Query 1"]);

    const other = store.openCompare(
      { source: "c2", sourceSchema: "live", targetSchema: "live" },
      "prod",
    );
    expect(store.snapshot().map(tabTitle)).toEqual(["next → live", "Query 1", "prod.live → live"]);
    // Picked again as a pair already open, the tab it was goes and the open one stays where it is.
    expect(store.openCompare(picked, "", other.id)).toBe(picked);
    expect(store.snapshot().map(tabTitle)).toEqual(["next → live", "Query 1"]);
    // A source's name follows its connection's.
    store.openCompare(other, "prod");
    expect(tabTitle(store.openCompare(other, "production"))).toBe("production.live → live");
    vi.runAllTimers();
    expect(new WorkspaceStore("db").snapshot().map(tabTitle)).toEqual([
      "next → live",
      "Query 1",
      "production.live → live",
    ]);
  });

  it("numbers query tabs and opens each table and the activity view once", () => {
    const store = new WorkspaceStore("db");
    const first = store.newQueryTab();
    const second = store.newQueryTab("SELECT 1");
    expect([first.title, second.title, second.sql]).toEqual(["Query 1", "Query 2", "SELECT 1"]);
    expect(store.openTable("shop", "orders")).toBe(store.openTable("shop", "orders"));
    expect(store.openActivity()).toBe(store.openActivity());
    expect(store.openJobs()).toBe(store.openJobs());
    expect(store.snapshot().map(tabTitle)).toEqual([
      "Query 1",
      "Query 2",
      "shop.orders",
      "Activity",
      "Scheduled jobs",
    ]);
  });

  it("closes the tabs of charts gone, but not the one shown", () => {
    const store = new WorkspaceStore("db");
    store.openChart("kept", "Kept");
    store.openChart("gone", "Gone");
    store.openChart("shown", "Shown");
    store.newQueryTab();
    store.closeGone("chart", (id) => id !== "kept", "shown");
    expect(store.snapshot().map(tabTitle)).toEqual(["Kept", "Shown", "Query 1"]);
  });

  it("closes the tabs of dashboards gone and leaves the charts' alone", () => {
    const store = new WorkspaceStore("db");
    store.openDashboard("same", "Board kept");
    store.openDashboard("gone", "Board gone");
    store.openChart("gone", "Chart of the same id");
    store.closeGone("dashboard", (id) => id === "gone");
    expect(store.snapshot().map(tabTitle)).toEqual(["Board kept", "Chart of the same id"]);
  });

  it("opens a dashboard's tab once, under its title as it is now", () => {
    const store = new WorkspaceStore("db");
    const tab = store.openDashboard("d1", "Sales");
    expect(store.openDashboard("d1", "Sales")).toBe(tab);
    expect(tabHref("abc", tab)).toBe("/c/abc/dashboard/d1");
    store.openDashboard("d1", "Sales by region");
    expect(store.snapshot().map(tabTitle)).toEqual(["Sales by region"]);
    expect(store.closeDashboard("d1")).toBeUndefined();
    expect(store.snapshot()).toEqual([]);
  });

  it("opens a chart's tab once, under the chart's title as it is now", () => {
    const store = new WorkspaceStore("db");
    const tab = store.openChart("c1", "Revenue");
    expect(store.openChart("c1", "Revenue")).toBe(tab);
    expect(tabHref("abc", tab)).toBe("/c/abc/chart/c1");
    store.openChart("c1", "Revenue by month");
    expect(store.snapshot().map(tabTitle)).toEqual(["Revenue by month"]);
    store.newQueryTab();
    expect(store.closeChart("c1")?.kind).toBe("query");
    expect(store.closeChart("c1")).toBeUndefined();
  });

  it("opens a saved query in its linked tab, follows its name, and unlinks a tab whose query is gone", () => {
    const store = new WorkspaceStore("db");
    const scores = { id: "Q1", name: "Scores", sql: "SELECT 1" };
    expect(store.savedTabId("Q1")).toBe("s-Q1");
    const tab = store.openSaved(scores);
    expect(tab).toMatchObject({ id: "s-Q1", title: "Scores", sql: "SELECT 1", savedId: "Q1" });
    store.updateQuery(tab.id, { sql: "SELECT 2" });
    expect(store.openSaved(scores).sql).toBe("SELECT 2");
    // Save as links the tab to another query: the first one opens in a tab of its own.
    store.updateQuery(tab.id, { savedId: "Q2", title: "Copy" });
    expect(store.savedTabId("Q1")).toBe("s-Q1-2");
    expect(store.openSaved(scores).id).toBe("s-Q1-2");
    store.syncSaved(new Map([["Q1", "Top scores"]]), (id) => id === "Q2");
    expect(store.snapshot()).toEqual([
      { id: "s-Q1", kind: "query", title: "Copy", sql: "SELECT 2" },
      { id: "s-Q1-2", kind: "query", title: "Top scores", sql: "SELECT 1", savedId: "Q1" },
    ]);
  });

  it("follows a file's text until its tab is edited, and says which file is gone", () => {
    const store = new WorkspaceStore("db");
    const file = { id: "queries/eu/a b.sql", name: "A", sql: "SELECT 1" };
    const tab = store.openSaved(file);
    expect(tab).toMatchObject({ id: "s-queries-eu-a-b-sql", base: "SELECT 1" });
    expect(store.syncFiles([file])).toEqual([]);
    expect(store.syncFiles([{ ...file, sql: "SELECT 2" }])).toEqual([file.id]);
    expect(store.tab(tab.id)).toMatchObject({ sql: "SELECT 2", base: "SELECT 2" });
    // Edited, the tab keeps its text, and its base still tells what it read.
    store.updateQuery(tab.id, { sql: "SELECT mine" });
    expect(store.syncFiles([{ ...file, sql: "SELECT 3" }])).toEqual([]);
    expect(store.tab(tab.id)).toMatchObject({ sql: "SELECT mine", base: "SELECT 2" });
    // The file saying what the tab does is no change.
    expect(store.syncFiles([{ ...file, sql: "SELECT mine" }])).toEqual([]);
    expect(store.tab(tab.id)).toMatchObject({ base: "SELECT mine" });
    store.moved("query", file.id, "queries/b.sql", "B");
    expect(store.tab(tab.id)).toMatchObject({ savedId: "queries/b.sql", title: "B" });
    store.syncSaved(new Map(), (id) => id === "queries/b.sql");
    expect(store.snapshot()).toEqual([
      { id: tab.id, kind: "query", title: "B", sql: "SELECT mine", lost: "queries/b.sql" },
    ]);
  });

  it("gives a chart's tab the id its file has, in its place in the strip", () => {
    const store = new WorkspaceStore("db");
    store.openChart("c1", "Revenue");
    const query = store.newQueryTab();
    const tab = store.moved("chart", "c1", "charts/revenue one.json");
    expect(store.snapshot()).toEqual([tab, query]);
    expect(tab).toMatchObject({ chartId: "charts/revenue one.json", title: "Revenue" });
    expect(tabHref("abc", tab!)).toBe("/c/abc/chart/charts%2Frevenue%20one.json");
    expect(store.moved("chart", "c1", "charts/x.json")).toBeUndefined();
  });

  it("updates only the query tab named", () => {
    const store = new WorkspaceStore("db");
    const query = store.newQueryTab();
    const table = store.openTable("shop", "orders");
    store.updateQuery(query.id, { sql: "SELECT 2" });
    store.updateQuery(table.id, { title: "renamed" });
    expect(store.tab(query.id)).toMatchObject({ title: "Query 1", sql: "SELECT 2" });
    expect(store.tab(table.id)).toEqual(table);
  });

  it("stores no value of a query's parameters, and drops them as the tab closes", () => {
    const store = new WorkspaceStore("db");
    const tab = store.newQueryTab("SELECT :a");
    setParameter(tabPlace("c1", tab.id), "a", { text: "hunter2" });
    store.updateQuery(tab.id, { sql: "SELECT :a, 1", asWritten: true });
    vi.runAllTimers();
    expect([...storage.values()].join()).toContain("SELECT :a, 1");
    expect([...storage.values()].join()).not.toContain("hunter2");
    store.close(tab.id);
    expect(parametersOf(tabPlace("c1", tab.id)).size).toBe(0);
  });

  it("closes a tab and names the neighbor to activate", () => {
    const store = new WorkspaceStore("db");
    const [a, b, c] = [store.newQueryTab(), store.newQueryTab(), store.newQueryTab()];
    expect(store.close(b.id)).toBe(c);
    expect(store.close(c.id)).toBe(a);
    expect(store.close("missing")).toBeUndefined();
    expect(store.close(a.id)).toBeUndefined();
    expect(store.snapshot()).toEqual([]);
  });

  it("notifies subscribers until they unsubscribe", () => {
    const store = new WorkspaceStore("db");
    const listener = vi.fn();
    const unsubscribe = store.subscribe(listener);
    store.newQueryTab();
    unsubscribe();
    store.newQueryTab();
    expect(listener).toHaveBeenCalledTimes(1);
  });

  it("saves after the changes settle and restores per identity", () => {
    const store = new WorkspaceStore("db");
    store.newQueryTab("SELECT 1");
    store.openTable("shop", "orders");
    vi.advanceTimersByTime(249);
    expect(storage.size).toBe(0);
    vi.advanceTimersByTime(1);
    expect([...storage.keys()]).toEqual(["dbselect.workspace.db"]);

    const restored = new WorkspaceStore("db");
    expect(restored.snapshot()).toEqual(store.snapshot());
    expect(restored.newQueryTab().title).toBe("Query 2");
    expect(new WorkspaceStore("other").snapshot()).toEqual([]);
  });

  it("keeps the tabs it can read beside one of a later version's", () => {
    const query = { id: "q1", kind: "query", title: "Query 1", sql: "SELECT 1" };
    const later = { id: "x", kind: "from-a-later-version" };
    storage.set(
      "dbselect.workspace.db",
      JSON.stringify({ tabs: [later, query, null], counter: 1 }),
    );
    expect(new WorkspaceStore("db").snapshot()).toEqual([query]);
  });

  it("starts empty from a saved workspace it cannot read", () => {
    const saved: Record<string, string> = {
      "not JSON": "{",
      "an unknown tab kind": JSON.stringify({ tabs: [{ id: "x", kind: "chart" }], counter: 1 }),
      "a table tab missing its name": JSON.stringify({
        tabs: [{ id: "x", kind: "table", schema: "s" }],
        counter: 1,
      }),
      "no counter": JSON.stringify({ tabs: [] }),
    };
    for (const [name, value] of Object.entries(saved)) {
      storage.set("dbselect.workspace.db", value);
      expect(new WorkspaceStore("db").snapshot(), name).toEqual([]);
    }
  });
});

describe("a compare's place", () => {
  const store = () => new WorkspaceStore("db");

  it("is one path, its schemas the query, each left out while it is empty", () => {
    const tests: Record<
      string,
      {
        source: string;
        sourceSchema: string;
        targetSchema: string;
        file?: { format: "dbml" | "snapshot"; path: string; schema?: string };
        view?: "data";
        table?: string;
        want: string;
      }
    > = {
      "nothing picked": { source: "", sourceSchema: "", targetSchema: "", want: "/c/c1/compare" },
      "the target alone": {
        source: "",
        sourceSchema: "",
        targetSchema: "live",
        want: "/c/c1/compare?to=live",
      },
      "two schemas of one connection": {
        source: "",
        sourceSchema: "my schema",
        targetSchema: "a&b",
        want: "/c/c1/compare?from=my+schema&to=a%26b",
      },
      "another connection's": {
        source: "c2",
        sourceSchema: "live",
        targetSchema: "live",
        want: "/c/c1/compare?source=c2&from=live&to=live",
      },
      "the data of two schemas": {
        source: "c2",
        sourceSchema: "next",
        targetSchema: "live",
        view: "data",
        want: "/c/c1/compare?source=c2&from=next&to=live&view=data",
      },
      "the data of one table, its source not picked": {
        source: "",
        sourceSchema: "",
        targetSchema: "live",
        view: "data",
        table: "order lines",
        want: "/c/c1/compare?to=live&view=data&table=order+lines",
      },
      "a file": {
        source: "",
        sourceSchema: "",
        targetSchema: "live",
        file: { format: "dbml", path: "/my files/a&b.dbml" },
        want: "/c/c1/compare?to=live&dbml=%2Fmy+files%2Fa%26b.dbml",
      },
      "a snapshot": {
        source: "",
        sourceSchema: "",
        targetSchema: "live",
        file: { format: "snapshot", path: "/v1.schema.json" },
        want: "/c/c1/compare?to=live&snapshot=%2Fv1.schema.json",
      },
      "a file's tables that name no schema": {
        source: "",
        sourceSchema: "",
        targetSchema: "live",
        file: { format: "dbml", path: "C:\\a.dbml", schema: "" },
        want: "/c/c1/compare?to=live&dbml=C%3A%5Ca.dbml&schema=",
      },
    };
    for (const [name, { want, ...comparison }] of Object.entries(tests)) {
      expect(compareHref("c1", comparison), name).toBe(want);
      expect(comparisonOf(want.slice(want.indexOf("?") + 1)), name).toEqual(comparison);
    }
  });

  it("keeps one tab for the two views of a pair of schemas, named for the table it is narrowed to", () => {
    const s = store();
    const pair = { source: "", sourceSchema: "next", targetSchema: "live" };
    const structure = s.openCompare(pair, "");
    const data = s.openCompare({ ...pair, view: "data" }, "");
    expect(data.id).toBe(structure.id);
    expect(s.snapshot().map((tab) => tabHref("c1", tab))).toEqual([
      "/c/c1/compare?from=next&to=live&view=data",
    ]);
    expect(tabTitle(data)).toBe("next → live");
    expect(tabShown("c1", data, { pathname: "/c/c1/compare", search: "?from=next&to=live" })).toBe(
      true,
    );
    const one = s.openCompare({ ...pair, view: "data", table: "plans" }, "");
    expect([one.id, tabTitle(one)]).toEqual([structure.id, "plans: next → live"]);
    expect(tabTitle(s.openCompare({ ...pair, sourceSchema: "", table: "plans" }, ""))).toBe(
      "Compare plans",
    );
  });

  it("tells one compare's tab from another's by the query, and any other tab by its path", () => {
    const s = store();
    const a = s.openCompare({ source: "", sourceSchema: "next", targetSchema: "live" }, "");
    const b = s.openCompare({ source: "c2", sourceSchema: "live", targetSchema: "live" }, "prod");
    const table = s.openTable("live", "orders");
    const at = (href: string) => {
      const [pathname, search = ""] = href.split("?");
      return { pathname: pathname!, search: search === "" ? "" : `?${search}` };
    };
    const tests: Record<string, { href: string; want: Tab[] }> = {
      "the first compare": { href: tabHref("c1", a), want: [a] },
      "the second, its query in another order": {
        href: "/c/c1/compare?to=live&from=live&source=c2",
        want: [b],
      },
      "a compare no tab is open for": { href: "/c/c1/compare?from=x&to=y", want: [] },
      "another connection's compare": { href: tabHref("c2", a), want: [] },
      "a table": { href: tabHref("c1", table), want: [table] },
    };
    for (const [name, { href, want }] of Object.entries(tests)) {
      expect(
        s.snapshot().filter((tab) => tabShown("c1", tab, at(href))),
        name,
      ).toEqual(want);
    }
  });
});

describe("tabHref", () => {
  it("routes each kind of tab, escaping names", () => {
    const tabs: Tab[] = [
      { id: "q1", kind: "query", title: "Query 1", sql: "" },
      { id: "t", kind: "table", schema: "my schema", name: "a/b" },
      { id: "activity", kind: "activity" },
      { id: "jobs", kind: "jobs" },
      { id: "index-report", kind: "index-report" },
      { id: "dump", kind: "dump" },
    ];
    expect(tabs.map((tab) => tabHref("c1", tab))).toEqual([
      "/c/c1/q/q1",
      "/c/c1/t/my%20schema/a%2Fb",
      "/c/c1/activity",
      "/c/c1/jobs",
      "/c/c1/index-report",
      "/c/c1/dump",
    ]);
  });
});
