import { askCertificate } from "~/backup/certificate-dialog";
import { isBackup } from "~/backup/words";
import { type Connection, Engine } from "~/gen/dbselect/v1/connection_pb";
import type { BackupLayout, DataFile, UnopenedFile } from "~/gen/dbselect/v1/files_pb";
import { DumpState } from "~/gen/dbselect/v1/dump_pb";
import { fileName } from "~/files/model";
import { client, errorMessage, queryClient, queryErrorOf } from "~/lib/api";
import { refreshSession, rememberConnection } from "~/lib/session";
import { dumpHref } from "~/workspace/store";
import { dumpQuery } from "./model";

/** KEY_CODE is the refusal of a backup whose certificate was not given, or was another one. */
const KEY_CODE = "backup-certificate";

/** connectDump opens the dump at a path as a read-only connection of its own, asking for what opens an encrypted one. */
async function connectDump(path: string): Promise<Connection> {
  try {
    return await connectFile(path);
  } catch (err) {
    if (queryErrorOf(err)?.code !== KEY_CODE) {
      throw err;
    }
    const opened = await askCertificate(path, err, (backup) =>
      connectFile(path, backup as BackupLayout),
    );
    if (!opened) {
      throw err;
    }
    return opened;
  }
}

async function connectFile(path: string, backup?: BackupLayout): Promise<Connection> {
  const { connection, unopenedFiles } = await client.connect({
    source: {
      case: "fields",
      value: {
        engine: Engine.FILES,
        target: { case: "files", value: { files: [{ path, backup } as DataFile] } },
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
  // A backup striped over several files is one connection, whichever of them opened it.
  const held = new Set<string>();
  for (const path of paths) {
    if (held.has(path)) {
      continue;
    }
    try {
      const connection = await connectDump(path);
      connection.files?.files.forEach((f) => held.add(f.path));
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
      `${fileName(path)} is not there, or does not read as a dump of PostgreSQL, MySQL, or MariaDB, or as a SQL Server backup`,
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
  if (isBackup(connection)) {
    // Read again in place: the server alone still has its certificate's password.
    await client.setOpenFiles({
      connectionId: connection.id,
      files: connection.files?.files ?? [],
    });
    await queryClient.invalidateQueries();
    return dumpHref(connection.id);
  }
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

/**
 * meetTable is a table of a dump by its name, the one of the schema where several have it, waited for while the read
 * may still come to it.
 */
export async function meetTable(
  connectionId: string,
  name: string,
  schema: string,
): Promise<{ schema: string; name: string } | undefined> {
  for (;;) {
    const dump = await queryClient.fetchQuery(dumpQuery(connectionId));
    const named = dump?.tables.filter((t) => t.name.toLowerCase() === name.toLowerCase());
    const met = named?.find((t) => t.schema === schema) ?? named?.[0];
    if (met || dump?.state !== DumpState.READING) {
      return met;
    }
    await new Promise((resolve) => window.setTimeout(resolve, MEETING_MS));
  }
}
