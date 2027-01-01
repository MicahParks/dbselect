import { useNavigate } from "react-router";

import { fileName } from "~/files/model";
import { unlockOne } from "~/files/unlock";
import { type Connection, Engine } from "~/gen/dbselect/v1/connection_pb";
import type { UnopenedFile } from "~/gen/dbselect/v1/files_pb";
import { client, errorMessage } from "~/lib/api";
import { refreshSession, rememberConnection } from "~/lib/session";
import { wantsPassword } from "./model";

async function connectAccess(path: string, filePassword = ""): Promise<Connection> {
  const { connection } = await client.connect({
    source: {
      case: "fields",
      value: { engine: Engine.ACCESS, target: { case: "file", value: path }, filePassword },
    },
  });
  if (!connection) {
    throw new Error(`${fileName(path)} could not be opened`);
  }
  return connection;
}

const unlocked = (path: string) =>
  unlockOne(path, (password) => connectAccess(path, password), wantsPassword);

/**
 * openAccess opens each of paths as a read-only connection of its own, and says which were refused. opened is the
 * first that was not. Those with a password are asked for it last, one at a time.
 */
export async function openAccess(
  paths: string[],
): Promise<{ opened: Connection | undefined; refused: UnopenedFile[] }> {
  let opened: Connection | undefined;
  const refused: UnopenedFile[] = [];
  const locked: string[] = [];
  const open = async (path: string, by: (path: string) => Promise<Connection>) => {
    try {
      const connection = await by(path);
      opened ??= connection;
    } catch (err) {
      if (by !== unlocked && wantsPassword(err)) {
        locked.push(path);
      } else {
        refused.push({ path, reason: errorMessage(err) } as UnopenedFile);
      }
    }
  };
  for (const path of paths) {
    await open(path, (p) => connectAccess(p));
  }
  for (const path of locked) {
    await open(path, unlocked);
  }
  if (opened) {
    await refreshSession();
    rememberConnection(opened.id);
  }
  return { opened, refused };
}

/** useReopenAccess opens a connection's file again, as it is on disk now, in place of the connection. */
export function useReopenAccess() {
  const navigate = useNavigate();
  return async (connection: Connection) => {
    const source = { case: "savedName", value: connection.savedName } as const;
    const opened =
      connection.savedName === ""
        ? await unlocked(connection.file)
        : (await client.connect({ source })).connection;
    if (opened) {
      await refreshSession();
      rememberConnection(opened.id);
      await navigate(`/c/${opened.id}`);
      await client.disconnect({ connectionId: connection.id });
      await refreshSession();
    }
  };
}
