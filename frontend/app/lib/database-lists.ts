import { queryOptions } from "@tanstack/react-query";

import { Engine, type SavedConnection } from "~/gen/dbselect/v1/connection_pb";
import type { DatabaseList } from "~/gen/dbselect/v1/database_list_pb";
import type { DatabaseRef } from "~/workspace/store";
import { databaseListClient, queryClient } from "./api";

// Only this window's screens change the lists; another window's change shows when this one is focused again.
export const databaseListsQuery = queryOptions({
  queryKey: ["databaseLists"],
  queryFn: () => databaseListClient.listDatabaseLists({}),
  staleTime: 0,
});

export function refreshDatabaseLists() {
  return queryClient.invalidateQueries({ queryKey: databaseListsQuery.queryKey });
}

const MYSQL = [Engine.MYSQL, Engine.MARIADB];

/** oneKind reports two engines one run may be on. An entry saved as MySQL may be MariaDB: a run finds out as it opens it. */
export function oneKind(a: Engine, b: Engine): boolean {
  return a === b || (MYSQL.includes(a) && MYSQL.includes(b));
}

/**
 * offeredLists are the lists a tab on engine may run on, by name: those with a saved connection of its kind, and
 * those with none saved any longer, so they can still be deleted.
 */
export function offeredLists(
  lists: DatabaseList[],
  saved: SavedConnection[],
  engine: Engine,
): DatabaseList[] {
  const engines = new Map(saved.map((c) => [c.name, c.engine]));
  return lists
    .filter(({ databases }) => {
      const kinds = databases.flatMap((d) => engines.get(d.connection) ?? []);
      return kinds.length === 0 || kinds.some((e) => oneKind(e, engine));
    })
    .sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: "base" }));
}

/** heldIn are a list's databases as a tab of the saved connection names them: its own by no connection. */
export function heldIn({ databases }: DatabaseList, savedName: string): DatabaseRef[] {
  return databases.map(({ connection, database }) => ({
    connection: connection === savedName ? "" : connection,
    database,
  }));
}

/** listedAs are a tab's databases as a list names them, each by a saved connection: undefined where the tab's is not saved. */
export function listedAs(on: DatabaseRef[], savedName: string): DatabaseRef[] | undefined {
  const named = on.map(({ connection, database }) => ({
    connection: connection || savedName,
    database,
  }));
  return named.every((d) => d.connection !== "") ? named : undefined;
}
