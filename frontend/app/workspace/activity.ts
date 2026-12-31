import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";

import type { BackendActivity } from "~/gen/dbselect/v1/activity_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import type { GridRow } from "~/grid/cells";
import { formatDuration } from "~/lib/text";

/** Session is one of the server's sessions as the activity view draws it. */
export interface Session {
  key: string;
  /** name is the session as its server names it: ClickHouse's query, Oracle's SID and serial, else its id. */
  name: string;
  /** id is the session as another's blockedBy names it: its pid, or its queryId where it has no pid. */
  id: string;
  pid: bigint;
  serial: bigint;
  queryId: string;
  /** stateChange is the session's as it was listed: one changed since is not signalled. */
  stateChange?: Timestamp;
  self: boolean;
  client: boolean;
  database: string;
  user: string;
  application: string;
  address: string;
  kind: string;
  state: string;
  wait: string;
  /** ran is how long its statement has run, in milliseconds, while it is active. */
  ran: number | null;
  query: string;
  /** blockedBy are the sessions whose locks it waits for, by id, on an engine that lists lock waits. */
  blockedBy: string[];
}

/** Chain is a session's place among the lock waits: what it waits for, and what waits for it. */
export interface Chain {
  /** holders are the listed sessions whose locks it waits for. */
  holders: Session[];
  /** blocking counts the sessions that wait for it, at once or behind another that does. */
  blocking: number;
  /** depth is the waits between it and a root blocker, which blocks others and waits for none: 0 is one. */
  depth: number;
  /** root is the root blocker its waits lead to, itself at depth 0. */
  root: Session;
}

/**
 * drawnOf cuts an id too long for its column into what comes before the part drawn, that part, and what comes
 * after. Ids differ at their ends, but for CockroachDB's 32 digits: the nanosecond the session began, 16 of them,
 * whose first are every recent session's, then a counter and the node, the same for each session of a node.
 */
export function drawnOf(id: string): [string, string, string] {
  if (id.length <= 20) return ["", id, ""];
  if (/^[0-9a-f]{32}$/.test(id)) return [id.slice(0, 6), id.slice(6, 16), id.slice(16)];
  return [id.slice(0, -12), id.slice(-12), ""];
}

/** Signal is what the customer asked of a session: its statement cancelled, or the session terminated. */
export interface Signal {
  session: Session;
  terminate: boolean;
}

/** SortKey is a column the sessions sort on: the state, the time running, the id, or who. */
export type SortKey = "state" | "ran" | "name" | "who";

/** Sort is the column the sessions sort on, and down for the reverse. */
export interface Sort {
  key: SortKey;
  down: boolean;
}

/** sessionOf is a session as the server listed it, its time running counted to readAt. */
export function sessionOf(b: BackendActivity, readAt: number): Session {
  const started = b.queryStartTime ? timestampDate(b.queryStartTime).getTime() : 0;
  const name =
    b.queryId !== "" ? b.queryId : b.serial === 0n ? String(b.pid) : `${b.pid},${b.serial}`;
  return {
    key: `${name}:${b.backendStartTime?.seconds ?? ""}`,
    name,
    id: b.queryId || String(b.pid),
    pid: b.pid,
    serial: b.serial,
    queryId: b.queryId,
    stateChange: b.stateChangeTime,
    self: b.isSelf,
    client: b.client,
    database: b.database,
    user: b.username,
    application: b.applicationName,
    address: b.clientAddress,
    kind: b.backendType,
    state: b.state,
    wait: b.waitEventType ? `${b.waitEventType}: ${b.waitEvent}` : b.waitEvent,
    ran: b.state === "active" && started > 0 ? Math.max(0, readAt - started) : null,
    query: b.query,
    blockedBy: [...b.blockedBy.map(String), ...b.blockedByQueryIds],
  };
}

/**
 * chainsOf places every session that waits for a listed session's lock, or holds one waited for, by its key.
 * A session that waits for several is under the root blocker its lowest holder leads to, as deep as its
 * longest wait; sessions that wait for each other, a deadlock the server is about to end, lead to one of them.
 */
export function chainsOf(sessions: Session[]): Map<string, Chain> {
  const byId = new Map(sessions.map((s) => [s.id, s]));
  const holders = new Map<string, Session[]>();
  const waiters = new Map<string, Session[]>();
  for (const s of sessions) {
    const held = s.blockedBy
      .map((id) => byId.get(id))
      .filter((h): h is Session => h !== undefined && h !== s)
      .sort(byPid);
    if (held.length === 0) continue;
    holders.set(s.key, held);
    for (const h of held) {
      waiters.set(h.key, [...(waiters.get(h.key) ?? []), s]);
    }
  }
  const blockedBehind = (s: Session): number => {
    const seen = new Set<string>([s.key]);
    const queue = [s];
    for (let next = queue.shift(); next; next = queue.shift()) {
      for (const w of waiters.get(next.key) ?? []) {
        if (!seen.has(w.key)) {
          seen.add(w.key);
          queue.push(w);
        }
      }
    }
    return seen.size - 1;
  };
  interface Place {
    depth: number;
    root: Session;
  }
  const placed = new Map<string, Place>();
  // A place read past a session already on the path is cut short there, and kept only for the session asked of.
  const place = (s: Session, path: Set<string>): Place & { cut: boolean } => {
    const known = placed.get(s.key);
    if (known) return { ...known, cut: false };
    const all = holders.get(s.key) ?? [];
    const held = all.filter((h) => !path.has(h.key));
    let cut = held.length !== all.length;
    path.add(s.key);
    const above = held.map((h) => place(h, path));
    path.delete(s.key);
    cut ||= above.some((p) => p.cut);
    const at: Place = {
      depth: above.reduce((deepest, p) => Math.max(deepest, p.depth + 1), 0),
      root: above[0]?.root ?? s,
    };
    if (!cut || path.size === 0) placed.set(s.key, at);
    return { ...at, cut };
  };
  const chains = new Map<string, Chain>();
  for (const s of sessions) {
    if (!holders.has(s.key) && !waiters.has(s.key)) continue;
    const { depth, root } = place(s, new Set());
    chains.set(s.key, {
      holders: holders.get(s.key) ?? [],
      blocking: blockedBehind(s),
      depth,
      root,
    });
  }
  return chains;
}

/** inTransaction reports a session idle with a transaction open, which holds what it locked. */
export function inTransaction(s: Session): boolean {
  return s.state.startsWith("idle in transaction");
}

/** rank orders the states by how much they want looking at: running, holding a transaction, the rest, idle. */
function rank(s: Session): number {
  if (s.state === "active") return 0;
  if (inTransaction(s)) return 1;
  if (s.state === "") return 4;
  return s.state === "idle" ? 3 : 2;
}

/** byPid orders two sessions by pid, those that have none by name. */
function byPid(a: Session, b: Session): number {
  return a.pid === b.pid ? a.name.localeCompare(b.name) : a.pid < b.pid ? -1 : 1;
}

/**
 * compareChains orders two sessions of the lock waits: the root blocker that blocks the most first, each
 * followed by the sessions that wait behind it, the nearest first.
 */
function compareChains(a: Session, b: Session, chains: Map<string, Chain>): number {
  const ca = chains.get(a.key)!;
  const cb = chains.get(b.key)!;
  if (ca.root.key !== cb.root.key) {
    const blocked = (root: Session) => chains.get(root.key)?.blocking ?? 0;
    return blocked(cb.root) - blocked(ca.root) || byPid(ca.root, cb.root);
  }
  return ca.depth - cb.depth || (b.ran ?? -1) - (a.ran ?? -1) || byPid(a, b);
}

/**
 * compareSessions orders two sessions by the sort's column; sorted by state, the lock waits come before the
 * other running sessions, each root blocker with its waiters after it, and those of one state go the longest
 * running first, then by id.
 */
export function compareSessions(
  a: Session,
  b: Session,
  sort: Sort,
  chains: Map<string, Chain> = new Map(),
): number {
  const way = sort.down ? -1 : 1;
  switch (sort.key) {
    case "ran":
      return way * ((a.ran ?? -1) - (b.ran ?? -1));
    case "name":
      return way * byPid(a, b);
    case "who":
      return way * `${a.user} ${a.database}`.localeCompare(`${b.user} ${b.database}`);
    default: {
      const tier = (s: Session) => (chains.has(s.key) ? -1 : rank(s));
      if (tier(a) === -1 && tier(b) === -1) return compareChains(a, b, chains);
      return way * (tier(a) - tier(b)) || (b.ran ?? -1) - (a.ran ?? -1) || byPid(a, b);
    }
  }
}

/** VIEWER_COLUMNS are a session's facts as the cell viewer shows them, its query last. */
export const VIEWER_COLUMNS = [
  "id",
  "database",
  "user",
  "application",
  "client",
  "state",
  "wait",
  "running for",
  "query",
].map((name) => ({ name, dataType: "text", category: TypeCategory.TEXT }));

/** QUERY_COLUMN is the query's index in VIEWER_COLUMNS, where a session opens in the cell viewer. */
export const QUERY_COLUMN = VIEWER_COLUMNS.length - 1;

/** viewerRow is a session as a row of VIEWER_COLUMNS. */
export function viewerRow(s: Session, i: number): GridRow {
  return {
    __i: i,
    c0: s.name,
    c1: s.database,
    c2: s.user,
    c3: s.application,
    c4: s.address,
    c5: s.state,
    c6: s.wait,
    c7: s.ran === null ? "" : formatDuration(s.ran),
    c8: s.query,
  };
}
