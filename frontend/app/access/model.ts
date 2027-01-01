import { queryOptions, useQuery } from "@tanstack/react-query";

import type { AccessFile } from "~/gen/dbselect/v1/access_pb";
import { type Connection, Engine } from "~/gen/dbselect/v1/connection_pb";
import { client, queryErrorOf } from "~/lib/api";
import { countOf } from "~/lib/text";

/** isAccess reports a connection to a Microsoft Access database. */
export function isAccess(connection: Connection): boolean {
  return connection.engine === Engine.ACCESS;
}

/** isAccessPath reports a file whose name says it is an Access database. */
export function isAccessPath(path: string): boolean {
  return /\.(mdb|mde|mdt|accdb|accde|accdt|accdr)$/i.test(path);
}

/** wantsPassword reports a file that did not open for its password: none was given, or another. */
export function wantsPassword(error: unknown): boolean {
  return queryErrorOf(error)?.code === "PASSWORD";
}

const LOOK_MS = 15_000;

/** useAccessFile is what an Access database holds and how its file is now, looked at again while it is open. */
export function useAccessFile(connection: Connection): AccessFile | undefined {
  return useQuery({
    ...queryOptions({
      queryKey: ["accessFile", connection.id],
      queryFn: async () => (await client.getAccessFile({ connectionId: connection.id })).file,
    }),
    enabled: isAccess(connection),
    staleTime: 0,
    refetchInterval: LOOK_MS,
    refetchOnWindowFocus: true,
  }).data;
}

/** left counts what of the file only Access opens, in words: "4 forms", "1 macro". */
export function left(file: AccessFile): string[] {
  const kinds: [number, string][] = [
    [file.forms, "form"],
    [file.reports, "report"],
    [file.macros, "macro"],
    [file.modules, "module"],
    [file.pages, "data access page"],
  ];
  return kinds.flatMap(([n, one]) => (n > 0 ? [countOf(n, one)] : []));
}
