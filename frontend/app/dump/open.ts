import { type Connection, Engine } from "~/gen/dbselect/v1/connection_pb";
import type { DataFile, UnopenedFile } from "~/gen/dbselect/v1/files_pb";
import { DumpState } from "~/gen/dbselect/v1/dump_pb";
import { fileName } from "~/files/model";
import { client, errorMessage, queryClient } from "~/lib/api";
import { refreshSession, rememberConnection } from "~/lib/session";
import { dumpHref } from "~/workspace/store";
import { dumpQuery } from "./model";

/** connectDump opens the dump at a path as a read-only connection of its own. */
async function connectDump(path: string): Promise<Connection> {
  const { connection, unopenedFiles } = await client.connect({
    source: {
      case: "fields",
      value: {
        engine: Engine.FILES,
        target: { case: "files", value: { files: [{ path } as DataFile] } },
      },
    },
  });
  if (!connection) {
    throw new Error(unopenedFiles[0]?.reason || `${fileName(path)} could not be opened`);
  }
  return connection;
}

/** openDumps opens each of paths by itself, and says which were refused. opened is the first that was not. */
export async function openDumps(
  paths: string[],
): Promise<{ opened: Connection | undefined; refused: UnopenedFile[] }> {
  let opened: Connection | undefined;
  const refused: UnopenedFile[] = [];
  for (const path of paths) {
    try {
      const connection = await connectDump(path);
      opened ??= connection;
    } catch (err) {
      refused.push({ path, reason: errorMessage(err) } as UnopenedFile);
    }
  }
  if (opened) {
    await refreshSession();
    rememberConnection(opened.id);
  }
  return { opened, refused };
}

/** findDump refuses a path that is no dump, by what there is at it. */
export async function findDump(path: string): Promise<void> {
  const { paths } = await client.findDumps({ paths: [path] });
  if (paths.length === 0) {
    throw new Error(
      `${fileName(path)} is not there, or does not read as a dump of PostgreSQL, MySQL, or MariaDB`,
    );
  }
}

/** openDumpFile opens the one file asked for as a dump, and answers where it is then shown. */
export async function openDumpFile(path: string): Promise<string> {
  await findDump(path);
  const connection = await connectDump(path);
  await refreshSession();
  rememberConnection(connection.id);
  return dumpHref(connection.id);
}

/** reopenDump reads a dump again from its start, as it is on disk now, and answers where it is then shown. */
export async function reopenDump(connection: Connection): Promise<string> {
  const path = connection.files?.files[0]?.path ?? "";
  const opened =
    connection.savedName === ""
      ? await connectDump(path)
      : (
          await client.connect({
            source: { case: "savedName", value: connection.savedName },
          })
        ).connection;
  await client.disconnect({ connectionId: connection.id });
  await refreshSession();
  if (!opened) {
    throw new Error(`${fileName(path)} could not be opened`);
  }
  rememberConnection(opened.id);
  return dumpHref(opened.id);
}

const MEETING_MS = 500;

/** meetTable is a table of a dump by its name alone, waited for while the read may still come to it. */
export async function meetTable(
  connectionId: string,
  name: string,
): Promise<{ schema: string; name: string } | undefined> {
  for (;;) {
    const dump = await queryClient.fetchQuery(dumpQuery(connectionId));
    const met = dump?.tables.find((t) => t.name.toLowerCase() === name.toLowerCase());
    if (met || dump?.state !== DumpState.READING) {
      return met;
    }
    await new Promise((resolve) => window.setTimeout(resolve, MEETING_MS));
  }
}
