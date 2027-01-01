import type { Connection, SavedConnection } from "~/gen/dbselect/v1/connection_pb";
import { persist, persisted } from "~/lib/persist";
import { address, identity } from "~/lib/session";
import { historyKey } from "./history";
import { tabsKey } from "./store";

/** sharesAddress reports an entry that may go to a connection's address. What it leaves to a default may be the same. */
function sharesAddress({ source, engine }: SavedConnection, c: Connection): boolean {
  if (source.case !== "fields") {
    // A URL is not listed: it may embed a password.
    return engine === c.engine;
  }
  const { target } = source.value;
  if (target.case === "file") {
    return target.value === c.file;
  }
  if (target.case !== "server" || c.file !== "") {
    return false;
  }
  const { host, port, username, database } = target.value;
  return (
    host === c.host &&
    (port === 0 || port === c.port) &&
    (username === "" || username === c.username) &&
    (database === "" || database === c.database)
  );
}

/**
 * adopt gives a connection over SSH what was kept under its address alone, by releases that left the SSH host out.
 * Where no other connection goes to that address, its tabs and its history move. Where one may, each takes a copy of
 * the tabs, since their text is the customer's work, and the history stays: it cannot be told which ran what.
 */
export async function adopt(
  connection: Connection,
  opened: readonly Connection[],
  saved: () => Promise<readonly SavedConnection[]>,
): Promise<void> {
  const from = address(connection);
  const to = identity(connection);
  if (from === to || persisted(tabsKey(to)) !== null) {
    return;
  }
  const tabs = persisted(tabsKey(from));
  const history = persisted(historyKey(from));
  if (tabs === null && history === null) {
    return;
  }
  const entries = await saved().catch(() => undefined);
  const alone =
    entries !== undefined &&
    !entries.some((e) => e.name !== connection.savedName && sharesAddress(e, connection)) &&
    !opened.some((c) => address(c) === from && identity(c) !== to);
  // What moves leaves its old place first: a value over half of what the storage takes has no room there twice.
  const move = (old: string, next: string, value: string | null, all: boolean) => {
    if (value === null) {
      return;
    }
    if (all) {
      persist(old, null);
    }
    if (!persist(next, value) && all) {
      persist(old, value);
    }
  };
  move(tabsKey(from), tabsKey(to), tabs, alone);
  if (alone) {
    move(historyKey(from), historyKey(to), history, true);
  }
}
