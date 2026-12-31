import { queryOptions, useQuery } from "@tanstack/react-query";
import { useSyncExternalStore } from "react";

import type { Engine } from "~/gen/dbselect/v1/connection_pb";
import { FileState, type FolderFile, FolderStatus } from "~/gen/dbselect/v1/folder_pb";
import { folderClient, queryClient } from "./api";
import { listenerSet } from "./listeners";
import { persist, persisted } from "./persist";

/** POLL is how often a screen asks for what is saved: an AI client, or a program that writes in the folder, adds to it. */
export const POLL = 5_000;

export const folderQuery = queryOptions({
  queryKey: ["folder"],
  queryFn: () => folderClient.getFolder({}),
  staleTime: 0,
  refetchInterval: POLL,
});

/** movePlanQuery is what the config file still keeps, and the file each would become. */
export const movePlanQuery = queryOptions({
  queryKey: ["folder", "plan"],
  queryFn: () => folderClient.planMoveToFolder({}),
  staleTime: 0,
});

/** useFolder is the folder that keeps saved work as files, or undefined while none is set. */
export function useFolder() {
  const folder = useQuery(folderQuery).data?.folder;
  return folder && folder.status !== FolderStatus.UNSPECIFIED ? folder : undefined;
}

/** useFolderReady reports a folder that can be written, which is then where what is saved goes. */
export function useFolderReady(): boolean {
  return useFolder()?.status === FolderStatus.READY;
}

/** refreshSaved reads again everything that is saved, wherever it is kept. */
export async function refreshSaved() {
  await Promise.all(
    ["folder", "savedQueries", "charts", "chart", "dashboards"].map((key) =>
      queryClient.invalidateQueries({ queryKey: [key] }),
    ),
  );
}

/** Filed is a query, a chart, or a dashboard, which may be kept as a file. */
interface Filed {
  connection: string;
  file?: FolderFile;
}

/** isFileId tells the id of what the folder keeps, a path, from the config file's and from memory's. */
export function isFileId(id: string): boolean {
  return id.includes("/");
}

/** runsOn reports a chart or a dashboard of the open connection: of its saved name, or a file that is for it. */
export function runsOn(item: Filed, connection: { savedName: string }): boolean {
  if (connection.savedName === "") {
    return false;
  }
  return item.file
    ? item.file.connections.includes(connection.savedName)
    : item.connection === connection.savedName;
}

/** fileName is a path's last part. */
export function fileName(path: string): string {
  return path.slice(path.lastIndexOf("/") + 1);
}

/** subfolderOf is where a file is under queries, charts, or dashboards: empty for the top. */
export function subfolderOf(path: string): string {
  return path.split("/").slice(1, -1).join("/");
}

/** stateBadge marks a file that was not read whole, or whose name another system could not hold. */
export function stateBadge(file: FolderFile | undefined): Badge | undefined {
  switch (file?.state) {
    case FileState.CONFLICT:
      return { text: "conflict", tone: "danger" };
    case FileState.BROKEN:
      return { text: file.path.endsWith(".sql") ? "broken head" : "broken", tone: "warning" };
    case FileState.NEWER:
      return { text: "newer", tone: "quiet" };
    case FileState.UNREAD:
      return { text: "not read", tone: "quiet" };
    default:
      return file?.problem ? { text: "name", tone: "warning" } : undefined;
  }
}

export interface Badge {
  text: string;
  tone?: "danger" | "warning" | "quiet";
}

const RESERVED = /^(con|prn|aux|nul|com[0-9]|lpt[0-9])$/;
const LONGEST = 60;

/**
 * stemOf is the file's name the server gives a query, a chart, or a dashboard, without its extension: letters and
 * digits in lower case, a hyphen between words. It is empty where the name has neither.
 */
export function stemOf(name: string, noun: string): string {
  let stem = name
    .normalize("NFC")
    .toLowerCase()
    .replace(/[^\p{L}\p{Nd}\p{M}]+/gu, "-")
    .replace(/^-|-$/g, "");
  const letters = [...stem];
  if (letters.length > LONGEST) {
    stem = letters.slice(0, LONGEST).join("");
    const at = stem.lastIndexOf("-");
    stem = at > 0 ? stem.slice(0, at) : stem;
  }
  return RESERVED.test(stem) ? `${stem}-${noun}` : stem;
}

/** bearable reports a name a file could have on every system, but for its capitals and its spaces. */
export function bearable(name: string): boolean {
  return !/[<>:"/\\|?*]/.test(name);
}

/** Dir is the folder's own folder for a kind of thing. */
export type Dir = "queries" | "charts" | "dashboards";

const nouns: Record<Dir, string> = { queries: "query", charts: "chart", dashboards: "dashboard" };

/** pathFor is the file a new name makes, or empty where the name makes none. */
export function pathFor(dir: Dir, name: string, subfolder: string): string {
  const stem = stemOf(name, nouns[dir]);
  const sub = subfolder
    .split("/")
    .map((part) => part.trim())
    .filter((part) => part !== "");
  return stem === "" ? "" : [dir, ...sub, stem + (dir === "queries" ? ".sql" : ".json")].join("/");
}

/** takenBy is why a new file cannot have its path: another has it, or one that only its capitals tell apart. */
export function takenBy(path: string, there: string[]): string {
  const same = there.find((p) => p.toLowerCase() === path.toLowerCase());
  if (same === undefined || path === "") {
    return "";
  }
  return same === path
    ? `${fileName(same)} is already there.`
    : `${fileName(same)} is there, and on Windows and macOS the two would be one file.`;
}

/** PlaceInit is where a new file goes, as a request says it. */
export interface PlaceInit {
  subfolder: string;
  kind: string;
  engine: Engine;
}

const MOVED = "dbselect.movedToFolder";

/** rememberMoved keeps the ids of what was moved into the folder, so the tabs it is open in follow it. */
export function rememberMoved(ids: [from: string, to: string][]): void {
  persist(MOVED, JSON.stringify([...movedIds(), ...ids]));
}

/** movedIds are the ids of what was moved into the folder, each with the one it has now. */
export function movedIds(): [from: string, to: string][] {
  try {
    const kept: unknown = JSON.parse(persisted(MOVED) ?? "[]");
    return Array.isArray(kept) ? (kept as [string, string][]) : [];
  } catch {
    return [];
  }
}

// What this customer ran, by the chart's id. A folder's file is whoever's can write there: a chart whose statement is
// not the one that was run here waits to be asked, and is never run by a pull.
const RAN = "dbselect.ranFiles";
const ranListeners = listenerSet();
let ran: Record<string, string> | undefined;

function ranFiles(): Record<string, string> {
  if (ran === undefined) {
    try {
      const kept: unknown = JSON.parse(persisted(RAN) ?? "{}");
      ran = typeof kept === "object" && kept !== null ? (kept as Record<string, string>) : {};
    } catch {
      ran = {};
    }
  }
  return ran;
}

interface FiledChart {
  id: string;
  sql: string;
  file?: FolderFile;
}

const LONG = 4_000;

/** markOf is what is kept of a statement that ran: the statement, or its file's revision where it is long. */
function markOf(chart: FiledChart): string {
  return chart.sql.length <= LONG ? chart.sql : (chart.file?.revision ?? "");
}

/** waits reports a file's chart whose statement is not the one last run here. fresh is one never run here. */
export function waits(chart: FiledChart, freshWaits: boolean): boolean {
  const mark = ranFiles()[chart.id];
  return chart.file !== undefined && (mark === undefined ? freshWaits : mark !== markOf(chart));
}

/** rememberRan keeps the statement a file's chart was run with. */
export function rememberRan(chart: FiledChart): void {
  if (chart.file && ranFiles()[chart.id] !== markOf(chart)) {
    remember(chart.id, markOf(chart));
  }
}

/** openedBefore reports a dashboard whose charts this customer has run by opening it. */
export function openedBefore(id: string): boolean {
  return ranFiles()[id] !== undefined;
}

/** rememberOpened keeps that a dashboard was opened. */
export function rememberOpened(id: string): void {
  if (!openedBefore(id)) {
    remember(id, "opened");
  }
}

function remember(id: string, mark: string) {
  ran = { ...ranFiles(), [id]: mark };
  persist(RAN, JSON.stringify(ran));
  ranListeners.notify();
}

/** useRanFiles draws again when a statement is remembered. */
export function useRanFiles(): void {
  useSyncExternalStore(ranListeners.subscribe, ranFiles, ranFiles);
}
