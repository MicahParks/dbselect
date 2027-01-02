import { useSyncExternalStore } from "react";

import { isFileId } from "~/lib/folder";
import { fileName } from "~/files/model";
import { listenerSet } from "~/lib/listeners";
import { keepTabs, keptTabs } from "./kept-tabs";
import { manyRuns } from "./many-runs";
import { forgetParameters } from "./parameters";

/** DatabaseRef names a database a tab runs on beside others: a saved connection's, or one of the tab's own server. */
export interface DatabaseRef {
  /** connection is a saved connection's name, empty for the tab's own. */
  connection: string;
  /** database is another database of that connection's server, empty for the connection's own. */
  database: string;
}

export interface QueryTab {
  id: string;
  kind: "query";
  title: string;
  sql: string;
  /** savedId links the tab to a saved query: the tab bears its name, and Save overwrites its SQL. */
  savedId?: string;
  /** base is the text of the linked query's file as this tab last read or wrote it: another text now is a change. */
  base?: string;
  /** lost is the file the tab was linked to, which is no longer in the folder. */
  lost?: string;
  /** asWritten sends the text as it stands: a :name in it is the database's, and none is asked for. */
  asWritten?: boolean;
  /** stages shows the aggregate at the cursor as its stages, in the editor's place. */
  stages?: boolean;
  /** previews is what a stage's preview reads: the first documents where it is unset. */
  previews?: "first" | "random" | "whole";
  /** previewsWait reads a stage's preview only when it is asked for, not as the text changes. */
  previewsWait?: boolean;
  /** previewsHidden draws the stages without what comes out of them. */
  previewsHidden?: boolean;
  /** on are the databases Run runs on, where they are not the connection's own alone. */
  on?: DatabaseRef[];
}

/** SavedText is a saved query as a tab opens it. */
interface SavedText {
  id: string;
  name: string;
  sql: string;
}

export interface TableTab {
  id: string;
  kind: "table";
  schema: string;
  name: string;
}

export interface SequenceTab {
  id: string;
  kind: "sequence";
  schema: string;
  name: string;
}

/** RoutineDraft is an edit of a routine's source that is not saved, and the source it was made from. */
export interface RoutineDraft {
  text: string;
  from: string;
}

/** RoutineTab is a function's, a procedure's, or a package's tab, with what was typed there and not saved. */
export interface RoutineTab {
  id: string;
  kind: "routine";
  schema: string;
  /** routineId is Routine.id, or a package's name. */
  routineId: string;
  /** title is its name and the types it takes, which tell it from an overload. */
  title: string;
  source?: RoutineDraft;
  /** body is a package's. */
  body?: RoutineDraft;
}

/** DumpTab is what a database dump is, for a connection that is one. */
export interface DumpTab {
  id: string;
  kind: "dump";
}

export interface ActivityTab {
  id: string;
  kind: "activity";
}

/** JobsTab is the jobs the server runs by itself. */
export interface JobsTab {
  id: string;
  kind: "jobs";
}

export interface IndexReportTab {
  id: string;
  kind: "index-report";
}

export interface ChartTab {
  id: string;
  kind: "chart";
  chartId: string;
  title: string;
}

export interface DashboardTab {
  id: string;
  kind: "dashboard";
  dashboardId: string;
  title: string;
}

/** DiagramTab is a schema's ER diagram, one a schema. */
export interface DiagramTab {
  id: string;
  kind: "diagram";
  schema: string;
}

/** GraphOf is the object a dependency graph is of: its DependencyKind, and a routine's id beside its name. */
export interface GraphOf {
  objectKind: number;
  schema: string;
  name: string;
  routineId: string;
}

/** DependenciesTab is the graph of what uses one object and what it uses, one an object. */
export interface DependenciesTab extends GraphOf {
  id: string;
  kind: "dependencies";
}

/** CompareView is what a compare shows of its two schemas: how they are built, or the rows they hold. */
export type CompareView = "structure" | "data";

/** SourceFormat is what a file that stands for a schema is written in. */
export type SourceFormat = "dbml" | "snapshot";

const sourceFormats: SourceFormat[] = ["dbml", "snapshot"];

/** ComparedFile is a file as a compare's source, read from its path each time. */
export interface ComparedFile {
  format: SourceFormat;
  path: string;
  /** schema is the one picked of a file that names several, empty for the tables that name none. */
  schema?: string;
}

/** Comparison is two schemas compared: the source's, and the target's, which is of the workspace's own connection. */
export interface Comparison {
  /** source is the source's connection, or empty for the workspace's own. */
  source: string;
  /** sourceSchema is empty until a source is picked. */
  sourceSchema: string;
  targetSchema: string;
  /** file is the source where it is a file and no connection's schema: source and sourceSchema are then empty. */
  file?: ComparedFile;
  /** view is what is shown of the two; the structure where it is unset. */
  view?: CompareView;
  /** table is the one table of the target the data view compares, where it compares one alone. */
  table?: string;
  /** sourceTable is the source's table it is paired with, where that was picked. */
  sourceTable?: string;
}

/** CompareTab is a compare of two schemas, one a pair of them, in the workspace of its target. */
export interface CompareTab extends Comparison {
  id: string;
  kind: "compare";
  /** sourceLabel names another connection's source in the tab's title, and is empty for the workspace's own. */
  sourceLabel: string;
}

/** Conversion is a schema converted into another database: the source's, and the target's, of the workspace's own connection. */
export interface Conversion {
  /** source is the source's connection, or empty for the workspace's own. */
  source: string;
  sourceSchema: string;
  targetSchema: string;
}

/** ConvertTab is a conversion, in the workspace of its target. */
export interface ConvertTab extends Conversion {
  id: string;
  kind: "convert";
  sourceLabel: string;
}

/** TestDataTab is a schema's plan of made-up rows, one a schema. */
export interface TestDataTab {
  id: string;
  kind: "test-data";
  schema: string;
  /** recipe is what was chosen there, as text only that tab reads. */
  recipe?: string;
}

export type Tab =
  | QueryTab
  | TableTab
  | SequenceTab
  | RoutineTab
  | DumpTab
  | ActivityTab
  | JobsTab
  | IndexReportTab
  | ChartTab
  | DashboardTab
  | DiagramTab
  | DependenciesTab
  | CompareTab
  | ConvertTab
  | TestDataTab;

/** Kept are the tabs of what the server keeps, which close when it is gone. */
type Kept = ChartTab | DashboardTab;

interface Persisted {
  tabs: Tab[];
  counter: number;
}

function tableTabId(schema: string, name: string): string {
  return `t:${schema}.${name}`;
}

function diagramTabId(schema: string): string {
  return `er:${schema}`;
}

function dependenciesTabId(of: GraphOf): string {
  return `uses:${of.objectKind}:${of.schema}.${of.name}:${of.routineId}`;
}

/** compareTabId names a compare's tab by its two schemas alone: its view and its table are what the tab shows. */
export function compareTabId(c: Comparison): string {
  if (c.file) {
    return `cmp:${c.file.format}:${c.file.path}#${c.file.schema ?? ""}>${c.targetSchema}`;
  }
  return `cmp:${c.source}/${c.sourceSchema}>${c.targetSchema}`;
}

/** convertTabId names a conversion's tab by its two schemas. */
export function convertTabId(c: Conversion): string {
  return `cnv:${c.source}/${c.sourceSchema}>${c.targetSchema}`;
}

export function testDataTabId(schema: string): string {
  return `gen:${schema}`;
}

function sequenceTabId(schema: string, name: string): string {
  return `s:${schema}.${name}`;
}

export function routineTabId(schema: string, routineId: string): string {
  return `r:${schema}.${routineId}`;
}

function chartTabId(chartId: string): string {
  return `chart:${chartId}`;
}

function dashboardTabId(dashboardId: string): string {
  return `dashboard:${dashboardId}`;
}

function keptId(tab: Kept): string {
  return tab.kind === "chart" ? tab.chartId : tab.dashboardId;
}

const DUMP_TAB_ID = "dump";
const ACTIVITY_TAB_ID = "activity";
const JOBS_TAB_ID = "jobs";
const INDEX_REPORT_TAB_ID = "index-report";

/** WorkspaceStore holds one connection's open tabs, persisted per database identity. */
export class WorkspaceStore {
  private state: Persisted;
  private listeners = listenerSet();
  private saveTimer: number | undefined;
  private key: string;

  constructor(identity: string) {
    this.key = tabsKey(identity);
    this.state = load(this.key);
  }

  /** renamed is the same store kept under another identity: a connection's files change while it is open. */
  renamed(identity: string): this {
    if (this.key !== tabsKey(identity)) {
      this.key = tabsKey(identity);
      window.clearTimeout(this.saveTimer);
      this.save();
    }
    return this;
  }

  snapshot = (): Tab[] => this.state.tabs;

  subscribe = this.listeners.subscribe;

  tab(id: string): Tab | undefined {
    return this.state.tabs.find((t) => t.id === id);
  }

  newQueryTab(sql = ""): QueryTab {
    const counter = this.state.counter + 1;
    const tab: QueryTab = {
      id: `q${Date.now().toString(36)}${counter}`,
      kind: "query",
      title: `Query ${counter}`,
      sql,
    };
    this.commit({ tabs: [...this.state.tabs, tab], counter });
    return tab;
  }

  openTable(schema: string, name: string): TableTab {
    return this.openOnce({ id: tableTabId(schema, name), kind: "table", schema, name });
  }

  openSequence(schema: string, name: string): SequenceTab {
    return this.openOnce({ id: sequenceTabId(schema, name), kind: "sequence", schema, name });
  }

  /** openRoutine is the routine's tab, opened if it was not, under title where the caller knows it. */
  openRoutine(schema: string, routineId: string, title?: string): RoutineTab {
    const tab = this.openOnce<RoutineTab>({
      id: routineTabId(schema, routineId),
      kind: "routine",
      schema,
      routineId,
      title: title ?? routineId,
    });
    if (title === undefined || tab.title === title) {
      return tab;
    }
    return this.patchRoutine(tab, { title });
  }

  /** draftRoutine keeps what was typed over a part of a routine's source, or with none lets it go. */
  draftRoutine(id: string, part: "source" | "body", draft: RoutineDraft | undefined): void {
    const tab = this.tab(id);
    if (tab?.kind === "routine" && (tab[part] || draft)) {
      this.patchRoutine(tab, { [part]: draft });
    }
  }

  private patchRoutine(tab: RoutineTab, patch: Partial<RoutineTab>): RoutineTab {
    const next = { ...tab, ...patch };
    this.commit({
      ...this.state,
      tabs: this.state.tabs.map((t) => (t.id === tab.id ? next : t)),
    });
    return next;
  }

  /** moveRoutine is the tab of a routine whose id a change of its signature changed, in its old tab's place. */
  moveRoutine(from: string, schema: string, routineId: string, title: string): RoutineTab {
    const tab: RoutineTab = {
      id: routineTabId(schema, routineId),
      kind: "routine",
      schema,
      routineId,
      title,
    };
    this.commit({
      ...this.state,
      tabs: this.state.tabs.filter((t) => t.id !== tab.id).map((t) => (t.id === from ? tab : t)),
    });
    return tab;
  }

  openDump(): DumpTab {
    return this.openOnce({ id: DUMP_TAB_ID, kind: "dump" });
  }

  openActivity(): ActivityTab {
    return this.openOnce({ id: ACTIVITY_TAB_ID, kind: "activity" });
  }

  openJobs(): JobsTab {
    return this.openOnce({ id: JOBS_TAB_ID, kind: "jobs" });
  }

  openIndexReport(): IndexReportTab {
    return this.openOnce({ id: INDEX_REPORT_TAB_ID, kind: "index-report" });
  }

  /** savedTabId is the tab a saved query opens in: the one linked to it, else the one openSaved makes. */
  savedTabId(savedId: string): string {
    const linked = this.state.tabs.find((t) => t.kind === "query" && t.savedId === savedId);
    if (linked) {
      return linked.id;
    }
    const first = `s-${savedId.replace(/[^\p{L}\p{N}]+/gu, "-")}`;
    let id = first;
    for (let n = 2; this.tab(id); n++) {
      id = `${first}-${n}`;
    }
    return id;
  }

  /** openSaved is the saved query's tab: the one linked to it, else a new one holding its SQL under its name. */
  openSaved(saved: SavedText): QueryTab {
    return this.openOnce({
      id: this.savedTabId(saved.id),
      kind: "query",
      title: saved.name,
      sql: saved.sql,
      savedId: saved.id,
      ...(isFileId(saved.id) ? { base: saved.sql } : {}),
    });
  }

  /**
   * syncFiles gives each tab linked to a file the file's text as it is now, unless the tab was edited: that one keeps
   * its own, and its base tells that the file changed. It returns the names of the queries read again.
   */
  syncFiles(files: SavedText[]): string[] {
    const reread: string[] = [];
    const now = new Map(files.map((q) => [q.id, q]));
    let changed = false;
    const tabs = this.state.tabs.map((t) => {
      const file = t.kind === "query" && t.savedId !== undefined ? now.get(t.savedId) : undefined;
      if (t.kind !== "query" || !file || t.base === file.sql) {
        return t;
      }
      if (t.base !== undefined && t.sql !== file.sql && t.sql !== t.base) {
        return t;
      }
      changed = true;
      if (t.base !== undefined && t.sql !== file.sql) {
        reread.push(t.savedId!);
        return { ...t, sql: file.sql, base: file.sql };
      }
      return { ...t, base: file.sql };
    });
    if (changed) {
      this.commit({ ...this.state, tabs });
    }
    return reread;
  }

  /** moved gives the tab of what a saved query, a chart, or a dashboard was the id it has now. */
  moved(kind: "query" | Kept["kind"], from: string, to: string, named?: string): Tab | undefined {
    let found: Tab | undefined;
    const tabs = this.state.tabs.map((t): Tab => {
      if (t.kind !== kind || (t.kind === "query" ? t.savedId : keptId(t as Kept)) !== from) {
        return t;
      }
      const title = named ?? (t as QueryTab | Kept).title;
      found =
        t.kind === "query"
          ? { ...t, savedId: to, title }
          : kind === "chart"
            ? { id: chartTabId(to), kind, chartId: to, title }
            : { id: dashboardTabId(to), kind: "dashboard", dashboardId: to, title };
      return found;
    });
    if (found) {
      const { id } = found;
      this.commit({
        ...this.state,
        tabs: tabs.filter((t, at) => t.id !== id || tabs.findIndex((o) => o.id === id) === at),
      });
    }
    return found;
  }

  /**
   * syncSaved names each linked tab as its saved query is named now, and unlinks the tab of each one gone, which
   * keeps its text.
   */
  syncSaved(names: Map<string, string>, gone: (id: string) => boolean): void {
    let changed = false;
    const tabs = this.state.tabs.map((t) => {
      if (t.kind !== "query" || t.savedId === undefined) {
        return t;
      }
      if (gone(t.savedId)) {
        changed = true;
        return {
          id: t.id,
          kind: t.kind,
          title: t.title,
          sql: t.sql,
          ...(isFileId(t.savedId) ? { lost: t.savedId } : {}),
        };
      }
      const name = names.get(t.savedId);
      if (name !== undefined && name !== t.title) {
        changed = true;
        return { ...t, title: name };
      }
      return t;
    });
    if (changed) {
      this.commit({ ...this.state, tabs });
    }
  }

  openDiagram(schema: string): DiagramTab {
    return this.openOnce({ id: diagramTabId(schema), kind: "diagram", schema });
  }

  openDependencies({ objectKind, schema, name, routineId }: GraphOf): DependenciesTab {
    const of = { objectKind, schema, name, routineId };
    return this.openOnce({ id: dependenciesTabId(of), kind: "dependencies", ...of });
  }

  /** openOnce is the tab of tab's id and kind where one is open, else tab, opened at the strip's end. */
  private openOnce<T extends Tab>(tab: T): T {
    const existing = this.tab(tab.id);
    if (existing?.kind === tab.kind) {
      return existing as T;
    }
    this.commit({ ...this.state, tabs: [...this.state.tabs, tab] });
    return tab;
  }

  /**
   * openCompare is the comparison's tab, opened if it was not, under its source's name as it is now and on the view
   * and the table it shows now. It takes the place of the tab `replacing` names, the one whose schemas were just
   * picked again, so the strip keeps its order.
   */
  openCompare(c: Comparison, sourceLabel: string, replacing?: string): CompareTab {
    const tab: CompareTab = {
      id: compareTabId(c),
      kind: "compare",
      source: c.source,
      sourceSchema: c.sourceSchema,
      targetSchema: c.targetSchema,
      sourceLabel,
      ...(c.file ? { file: c.file } : {}),
      ...(c.view === "data" ? { view: c.view } : {}),
      ...(c.table ? { table: c.table } : {}),
      ...(c.sourceTable ? { sourceTable: c.sourceTable } : {}),
    };
    return this.placed(
      tab,
      (open) =>
        open.sourceLabel === sourceLabel &&
        open.view === tab.view &&
        open.table === tab.table &&
        open.sourceTable === tab.sourceTable,
      replacing,
    );
  }

  /**
   * placed is a tab of two schemas in the strip: the one open where it is the same, else tab in its place, in
   * the place of the tab `replacing` names, or at the strip's end.
   */
  private placed<T extends CompareTab | ConvertTab>(
    tab: T,
    same: (open: T) => boolean,
    replacing?: string,
  ): T {
    const existing = this.tab(tab.id);
    const replaced = replacing !== undefined && replacing !== tab.id && this.tab(replacing);
    const open = existing?.kind === tab.kind && same(existing as T) ? (existing as T) : tab;
    if (open === existing && !replaced) {
      return open;
    }
    const tabs = existing
      ? this.state.tabs.filter((t) => t.id !== replacing).map((t) => (t.id === tab.id ? open : t))
      : replaced
        ? this.state.tabs.map((t) => (t.id === replacing ? tab : t))
        : [...this.state.tabs, tab];
    this.commit({ ...this.state, tabs });
    return open;
  }

  /** openConvert is the conversion's tab, opened if it was not, in the place of the tab `replacing` names. */
  openConvert(c: Conversion, sourceLabel: string, replacing?: string): ConvertTab {
    const tab: ConvertTab = {
      id: convertTabId(c),
      kind: "convert",
      source: c.source,
      sourceSchema: c.sourceSchema,
      targetSchema: c.targetSchema,
      sourceLabel,
    };
    return this.placed(tab, (open) => open.sourceLabel === sourceLabel, replacing);
  }

  openTestData(schema: string): TestDataTab {
    return this.openOnce({ id: testDataTabId(schema), kind: "test-data", schema });
  }

  /** keepRecipe keeps what was chosen in a test data tab, so a reload and a new connection find it. */
  keepRecipe(id: string, recipe: string): void {
    const tabs = this.state.tabs.map((t) =>
      t.id === id && t.kind === "test-data" ? { ...t, recipe } : t,
    );
    this.commit({ ...this.state, tabs });
  }

  /** openChart is the chart's tab, opened if it was not, under the chart's title as it is now. */
  openChart(chartId: string, title: string): ChartTab {
    return this.openKept({ id: chartTabId(chartId), kind: "chart", chartId, title });
  }

  /** openDashboard is the dashboard's tab, opened if it was not, under the dashboard's title as it is now. */
  openDashboard(dashboardId: string, title: string): DashboardTab {
    return this.openKept({
      id: dashboardTabId(dashboardId),
      kind: "dashboard",
      dashboardId,
      title,
    });
  }

  private openKept<T extends Kept>(tab: T): T {
    const existing = this.tab(tab.id);
    if (existing?.kind === tab.kind && existing.title === tab.title) {
      return existing as T;
    }
    const tabs = existing
      ? this.state.tabs.map((t) => (t.id === tab.id ? tab : t))
      : [...this.state.tabs, tab];
    this.commit({ ...this.state, tabs });
    return tab;
  }

  /**
   * closeGone closes the tab of each chart or dashboard of the kind that is gone but the one shown, whose tab
   * says why it cannot open.
   */
  closeGone(kind: Kept["kind"], gone: (id: string) => boolean, shown?: string): void {
    const tabs = this.state.tabs.filter(
      (t) => t.kind !== kind || keptId(t) === shown || !gone(keptId(t)),
    );
    if (tabs.length !== this.state.tabs.length) {
      this.commit({ ...this.state, tabs });
    }
  }

  /** closeChart closes a chart's tab, if it is open, and returns the tab to show in its place. */
  closeChart(chartId: string): Tab | undefined {
    return this.close(chartTabId(chartId));
  }

  /** closeDashboard closes a dashboard's tab, if it is open, and returns the tab to show in its place. */
  closeDashboard(dashboardId: string): Tab | undefined {
    return this.close(dashboardTabId(dashboardId));
  }

  updateQuery(id: string, patch: Partial<Omit<QueryTab, "id" | "kind">>): void {
    const tabs = this.state.tabs.map((t) =>
      t.id === id && t.kind === "query" ? { ...t, ...patch } : t,
    );
    this.commit({ ...this.state, tabs });
  }

  /** close removes a tab and returns the neighbor that should become active, if any remain. */
  close(id: string): Tab | undefined {
    const index = this.state.tabs.findIndex((t) => t.id === id);
    if (index < 0) {
      return undefined;
    }
    const tabs = this.state.tabs.filter((t) => t.id !== id);
    this.commit({ ...this.state, tabs });
    forgetParameters(id);
    manyRuns.forgetTab(id);
    return tabs[Math.min(index, tabs.length - 1)];
  }

  /** closeTable closes a table's tab where one is open, and returns the neighbor that should become active. */
  closeTable(schema: string, name: string): Tab | undefined {
    const tab = this.state.tabs.find(
      (t) => t.kind === "table" && t.schema === schema && t.name === name,
    );
    return tab && this.close(tab.id);
  }

  private commit(next: Persisted): void {
    this.state = next;
    this.listeners.notify();
    window.clearTimeout(this.saveTimer);
    this.saveTimer = window.setTimeout(this.save, 250);
  }

  /** save writes the tabs to the browser's storage now: a store about to be read from it by another. */
  save = (): void => {
    keepTabs(this.key, this.state);
  };
}

/** typedSince is a part's draft where it is no longer the text sent, or undefined. */
export function typedSince(
  tab: Tab | undefined,
  part: "source" | "body",
  sent: string,
): string | undefined {
  const text = tab?.kind === "routine" ? tab[part]?.text : undefined;
  return text === sent ? undefined : text;
}

export function tabsKey(identity: string): string {
  return `dbselect.workspace.${identity}`;
}

function load(key: string): Persisted {
  try {
    const kept = keptTabs(key);
    if (isPersisted(kept)) {
      // A tab only a later version opens is left out alone: the text in the others is the customer's work.
      return { ...kept, tabs: kept.tabs.filter(isTab) };
    }
  } catch {
    // Fall through to an empty workspace.
  }
  return { tabs: [], counter: 0 };
}

function isPersisted(v: unknown): v is Persisted {
  if (typeof v !== "object" || v === null) {
    return false;
  }
  const p = v as Partial<Persisted>;
  return Array.isArray(p.tabs) && typeof p.counter === "number";
}

function isOn(v: unknown): boolean {
  return (
    v === undefined ||
    (Array.isArray(v) &&
      v.every(
        (ref: Partial<DatabaseRef> | null) =>
          typeof ref?.connection === "string" && typeof ref.database === "string",
      ))
  );
}

function isTab(v: unknown): v is Tab {
  if (typeof v !== "object" || v === null) {
    return false;
  }
  const t = v as Partial<Tab>;
  if (typeof t.id !== "string") {
    return false;
  }
  switch (t.kind) {
    case "query":
      return (
        typeof (t as QueryTab).title === "string" &&
        typeof (t as QueryTab).sql === "string" &&
        (["savedId", "base", "lost"] as const).every((key) =>
          ["string", "undefined"].includes(typeof (t as QueryTab)[key]),
        ) &&
        isOn((t as QueryTab).on)
      );
    case "table":
      return typeof (t as TableTab).schema === "string" && typeof (t as TableTab).name === "string";
    case "sequence":
      return (
        typeof (t as SequenceTab).schema === "string" && typeof (t as SequenceTab).name === "string"
      );
    case "routine":
      return (
        (["schema", "routineId", "title"] as const).every(
          (key) => typeof (t as RoutineTab)[key] === "string",
        ) && [(t as RoutineTab).source, (t as RoutineTab).body].every(isDraft)
      );
    case "dump":
    case "activity":
    case "jobs":
    case "index-report":
      return true;
    case "diagram":
      return typeof (t as DiagramTab).schema === "string";
    case "dependencies":
      return (
        typeof (t as DependenciesTab).objectKind === "number" &&
        (["schema", "name", "routineId"] as const).every(
          (key) => typeof (t as DependenciesTab)[key] === "string",
        )
      );
    case "compare":
      return (
        (["source", "sourceLabel", "sourceSchema", "targetSchema"] as const).every(
          (key) => typeof (t as CompareTab)[key] === "string",
        ) &&
        isComparedFile((t as CompareTab).file) &&
        [undefined, "data"].includes((t as CompareTab).view) &&
        ["string", "undefined"].includes(typeof (t as CompareTab).table) &&
        ["string", "undefined"].includes(typeof (t as CompareTab).sourceTable)
      );
    case "convert":
      return (["source", "sourceLabel", "sourceSchema", "targetSchema"] as const).every(
        (key) => typeof (t as ConvertTab)[key] === "string",
      );
    case "test-data":
      return (
        typeof (t as TestDataTab).schema === "string" &&
        ["string", "undefined"].includes(typeof (t as TestDataTab).recipe)
      );
    case "chart":
      return (
        typeof (t as ChartTab).chartId === "string" && typeof (t as ChartTab).title === "string"
      );
    case "dashboard":
      return (
        typeof (t as DashboardTab).dashboardId === "string" &&
        typeof (t as DashboardTab).title === "string"
      );
    default:
      return false;
  }
}

function isDraft(v: RoutineDraft | undefined): boolean {
  return v === undefined || (typeof v.text === "string" && typeof v.from === "string");
}

export function useTabs(store: WorkspaceStore): Tab[] {
  return useSyncExternalStore(store.subscribe, store.snapshot, store.snapshot);
}

export function tabHref(connectionId: string, tab: Tab): string {
  switch (tab.kind) {
    case "query":
      return queryHref(connectionId, tab.id);
    case "table":
      return `/c/${connectionId}/t/${encodeURIComponent(tab.schema)}/${encodeURIComponent(tab.name)}`;
    case "sequence":
      return `/c/${connectionId}/s/${encodeURIComponent(tab.schema)}/${encodeURIComponent(tab.name)}`;
    case "routine":
      return routineHref(connectionId, tab.schema, tab.routineId);
    case "dump":
      return dumpHref(connectionId);
    case "activity":
      return `/c/${connectionId}/activity`;
    case "jobs":
      return `/c/${connectionId}/jobs`;
    case "index-report":
      return `/c/${connectionId}/index-report`;
    case "diagram":
      return diagramHref(connectionId, tab.schema);
    case "dependencies":
      return dependenciesHref(connectionId, tab);
    case "compare":
      return compareHref(connectionId, tab);
    case "convert":
      return convertHref(connectionId, tab);
    case "test-data":
      return testDataHref(connectionId, tab.schema);
    case "chart":
      return chartHref(connectionId, tab.chartId);
    case "dashboard":
      return dashboardHref(connectionId, tab.dashboardId);
  }
}

/** dumpHref is the tab that says what a connection's dump is. */
export function dumpHref(connectionId: string): string {
  return `/c/${connectionId}/dump`;
}

/** hrefAfter is where the workspace goes once a tab closes: the tab shown in its place, or no tab. */
export function hrefAfter(connectionId: string, next: Tab | undefined): string {
  return next ? tabHref(connectionId, next) : `/c/${connectionId}`;
}

/** queryHref is a query tab on an open connection, whether or not the tab is open yet. */
export function queryHref(connectionId: string, tabId: string): string {
  return `/c/${connectionId}/q/${encodeURIComponent(tabId)}`;
}

/** routineHref is a routine's tab, or a package's, on the routine of it that call names where one is. */
export function routineHref(
  connectionId: string,
  schema: string,
  routineId: string,
  call?: string,
): string {
  const href = `/c/${connectionId}/r/${encodeURIComponent(schema)}/${encodeURIComponent(routineId)}`;
  return call === undefined ? href : `${href}?call=${encodeURIComponent(call)}`;
}

/** diagramHref is a schema's ER diagram, centred on focus where one is named. */
export function diagramHref(connectionId: string, schema: string, focus?: string): string {
  const href = `/c/${connectionId}/er/${encodeURIComponent(schema)}`;
  return focus === undefined ? href : `${href}?focus=${encodeURIComponent(focus)}`;
}

/** dependenciesHref is the graph of what uses an object and what it uses. */
function dependenciesHref(connectionId: string, of: GraphOf): string {
  const href = `/c/${connectionId}/uses/${of.objectKind}/${encodeURIComponent(of.schema)}/${encodeURIComponent(of.name)}`;
  return of.routineId === "" ? href : `${href}/${encodeURIComponent(of.routineId)}`;
}

/** testDataHref is a schema's plan of made-up rows. */
export function testDataHref(connectionId: string, schema: string): string {
  return `/c/${connectionId}/test-data/${encodeURIComponent(schema)}`;
}

/** isComparedFile reports a stored tab's file as one this version reads, or as none. */
function isComparedFile(file: unknown): boolean {
  const f = file as ComparedFile | undefined;
  return (
    f === undefined ||
    (typeof f === "object" &&
      sourceFormats.includes(f.format) &&
      typeof f.path === "string" &&
      ["string", "undefined"].includes(typeof f.schema))
  );
}

const COMPARE_KEYS = { source: "source", sourceSchema: "from", targetSchema: "to" } as const;

/** sidesOf is a query that names the schemas of a compare or a conversion, each left out while it is empty. */
function sidesOf(c: Conversion): URLSearchParams {
  const named = Object.entries(COMPARE_KEYS).map(([field, key]) => [
    key,
    c[field as keyof typeof COMPARE_KEYS],
  ]);
  return new URLSearchParams(named.filter(([, name]) => name !== ""));
}

/** pageHref is a workspace's page with its query, where there is one. */
function pageHref(connectionId: string, page: string, query: URLSearchParams): string {
  return `/c/${connectionId}/${page}${query.size === 0 ? "" : `?${query}`}`;
}

/**
 * compareHref is a compare in its target's workspace. Its schemas are its query: a compare opens before its source is
 * picked. The data view and its one table are named there too.
 */
export function compareHref(connectionId: string, c: Comparison): string {
  const query = sidesOf(c);
  if (c.file) {
    query.set(c.file.format, c.file.path);
    if (c.file.schema !== undefined) {
      query.set("schema", c.file.schema);
    }
  }
  if (c.view === "data") {
    query.set("view", c.view);
  }
  if (c.table) {
    query.set("table", c.table);
  }
  if (c.table && c.sourceTable) {
    query.set("with", c.sourceTable);
  }
  return pageHref(connectionId, "compare", query);
}

/** comparisonOf is the comparison a compare's query names. */
export function comparisonOf(search: string): Comparison {
  const query = new URLSearchParams(search);
  const format = sourceFormats.find((f) => query.get(f)) ?? "dbml";
  const path = query.get(format);
  const schema = query.get("schema");
  return {
    ...(path ? { file: { format, path, ...(schema === null ? {} : { schema }) } } : {}),
    source: query.get(COMPARE_KEYS.source) ?? "",
    sourceSchema: query.get(COMPARE_KEYS.sourceSchema) ?? "",
    targetSchema: query.get(COMPARE_KEYS.targetSchema) ?? "",
    ...(query.get("view") === "data" ? { view: "data" as const } : {}),
    ...(query.get("table") ? { table: query.get("table")! } : {}),
    ...(query.get("with") ? { sourceTable: query.get("with")! } : {}),
  };
}

/** convertHref is a conversion in its target's workspace, its schemas its query as a compare's are. */
export function convertHref(connectionId: string, c: Conversion): string {
  return pageHref(connectionId, "convert", sidesOf(c));
}

/** conversionOf is the conversion a query names. */
export function conversionOf(search: string): Conversion {
  const { source, sourceSchema, targetSchema } = comparisonOf(search);
  return { source, sourceSchema, targetSchema };
}

/**
 * tabShown reports whether a location is the tab's. Every compare of a workspace is at one path, told apart by
 * its query, where any other tab is its path alone.
 */
export function tabShown(
  connectionId: string,
  tab: Tab,
  location: { pathname: string; search: string },
): boolean {
  if (tab.kind === "convert") {
    return (
      location.pathname === `/c/${connectionId}/convert` &&
      convertTabId(conversionOf(location.search)) === tab.id
    );
  }
  if (tab.kind !== "compare") {
    return location.pathname === tabHref(connectionId, tab);
  }
  return (
    location.pathname === `/c/${connectionId}/compare` &&
    compareTabId(comparisonOf(location.search)) === tab.id
  );
}

/** chartHref is a chart's tab on an open connection, whether or not the tab is open yet. */
export function chartHref(connectionId: string, chartId: string): string {
  return `/c/${connectionId}/chart/${encodeURIComponent(chartId)}`;
}

/** dashboardHref is a dashboard's tab on an open connection, whether or not the tab is open yet. */
export function dashboardHref(connectionId: string, dashboardId: string): string {
  return `/c/${connectionId}/dashboard/${encodeURIComponent(dashboardId)}`;
}

export function tabTitle(tab: Tab): string {
  switch (tab.kind) {
    case "query":
      return tab.title;
    case "table":
    case "sequence":
      return `${tab.schema}.${tab.name}`;
    case "routine":
      return tab.title;
    case "dump":
      return "This dump";
    case "activity":
      return "Activity";
    case "jobs":
      return "Scheduled jobs";
    case "index-report":
      return "Index report";
    case "diagram":
      return `${tab.schema} diagram`;
    case "dependencies":
      return `${tab.name} dependencies`;
    case "compare": {
      if (tab.file) {
        return `Compare ${fileName(tab.file.path)} → ${tab.targetSchema}`;
      }
      if (tab.table && tab.sourceTable) {
        // A file opened alone is a connection named as its one table is.
        const from =
          tab.sourceTable === tab.table && tab.sourceLabel !== ""
            ? tab.sourceLabel
            : tab.sourceTable;
        return `${from} → ${tab.table}`;
      }
      if (tab.view === "data" && tab.sourceLabel === "" && tab.sourceSchema === tab.targetSchema) {
        return "Compare data";
      }
      const pair =
        tab.sourceSchema === ""
          ? ""
          : `${tab.sourceLabel === "" ? "" : `${tab.sourceLabel}.`}${tab.sourceSchema} → ${tab.targetSchema}`;
      if (tab.table) {
        return pair === "" ? `Compare ${tab.table}` : `${tab.table}: ${pair}`;
      }
      return pair === "" ? "Compare schemas" : pair;
    }
    case "convert":
      return tab.sourceSchema === ""
        ? "Convert a database"
        : `Convert ${tab.sourceLabel === "" ? "" : `${tab.sourceLabel}.`}${tab.sourceSchema} → ${tab.targetSchema}`;
    case "test-data":
      return `Test data · ${tab.schema}`;
    case "chart":
    case "dashboard":
      return tab.title;
  }
}
