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
  };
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

/**
 * compareSessions orders two sessions by the sort's column; sorted by state, those of one state go the longest
 * running first, then by id.
 */
export function compareSessions(a: Session, b: Session, sort: Sort): number {
  const way = sort.down ? -1 : 1;
  switch (sort.key) {
    case "ran":
      return way * ((a.ran ?? -1) - (b.ran ?? -1));
    case "name":
      return way * (a.pid === b.pid ? a.name.localeCompare(b.name) : a.pid < b.pid ? -1 : 1);
    case "who":
      return way * `${a.user} ${a.database}`.localeCompare(`${b.user} ${b.database}`);
    default:
      return way * (rank(a) - rank(b)) || (b.ran ?? -1) - (a.ran ?? -1) || (a.pid < b.pid ? -1 : 1);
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
