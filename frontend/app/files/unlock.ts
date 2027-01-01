import type { MessageInitShape } from "@bufbuild/protobuf";
import type { CallOptions } from "@connectrpc/connect";

import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import type { ConnectRequestSchema } from "~/gen/dbselect/v1/dbselect_service_pb";
import type { UnopenedFile } from "~/gen/dbselect/v1/files_pb";
import { client, queryErrorOf } from "~/lib/api";
import { listenerSet } from "~/lib/listeners";

/** AskedPassword is a workbook or an Access database whose password is asked for. */
interface AskedPassword {
  path: string;
  /** wrong says that one was given which does not open it. */
  wrong: boolean;
  /** busy is a password being tried. */
  busy: boolean;
}

let asked: AskedPassword | null = null;
let answer: ((password: string | null) => void) | null = null;
const listeners = listenerSet();

export const askedPassword = {
  subscribe: listeners.subscribe,
  snapshot: () => asked,
  /** give tries a password, or for null gives the file up. */
  give(password: string | null) {
    const to = answer;
    answer = null;
    asked = asked && password !== null ? { ...asked, busy: true, wrong: false } : null;
    listeners.notify();
    to?.(password);
  },
};

function ask(path: string, wrong: boolean): Promise<string | null> {
  // One is asked for at a time: what asked before is given up.
  answer?.(null);
  asked = { path, wrong, busy: false };
  listeners.notify();
  return new Promise((resolve) => (answer = resolve));
}

/**
 * asking ends the asking once the work is done, and no sooner: a dialog that began to close takes the next file's
 * question with it.
 */
async function asking<T>(work: Promise<T>): Promise<T> {
  try {
    return await work;
  } finally {
    if (asked?.busy) {
      asked = null;
      listeners.notify();
    }
  }
}

/**
 * unlockOne opens the one file at a path, asking for its password for as long as locked says that is why it did not
 * open.
 */
export function unlockOne<T>(
  path: string,
  open: (password: string) => Promise<T>,
  locked: (error: unknown) => boolean,
): Promise<T> {
  const opened = async () => {
    let password = "";
    for (;;) {
      try {
        return await open(password);
      } catch (error) {
        const given = locked(error) ? await ask(path, password !== "") : null;
        if (given === null) {
          throw error;
        }
        password = given;
      }
    }
  };
  return asking(opened());
}

async function openAll(open: (passwords: Record<string, string>) => Promise<Opened>) {
  const passwords: Record<string, string> = {};
  for (;;) {
    try {
      return await open(passwords);
    } catch (error) {
      const path = queryErrorOf(error)?.lockedFiles[0];
      const password = path === undefined ? null : await ask(path, path in passwords);
      if (path === undefined || password === null) {
        throw error;
      }
      passwords[path] = password;
    }
  }
}

interface Opened {
  connection?: Connection;
  unopenedFiles: UnopenedFile[];
}

async function openLeft({ connection, unopenedFiles }: Opened): Promise<Opened> {
  const tried = new Set<string>();
  const givenUp = new Set<string>();
  for (;;) {
    const file = unopenedFiles.find((f) => f.locked && !givenUp.has(f.path));
    if (!connection || !file) {
      return { connection, unopenedFiles };
    }
    const password = await ask(file.path, tried.has(file.path));
    if (password === null) {
      givenUp.add(file.path);
      continue;
    }
    tried.add(file.path);
    const next = await client.setOpenFiles({
      connectionId: connection.id,
      files: [...(connection.files?.files ?? []), file.file ?? { path: file.path }],
      filePasswords: { [file.path]: password },
    });
    connection = next.connection;
    unopenedFiles = [...unopenedFiles.filter((f) => f !== file), ...next.unopenedFiles];
  }
}

/**
 * unlocking opens files, asking for the password of each that has one: first while none can be opened without, then of
 * those that were left out where the others opened, and adds these.
 */
export const unlocking = (
  open: (passwords: Record<string, string>) => Promise<Opened>,
): Promise<Opened> => asking(openAll(open).then(openLeft));

/** connect opens a connection as client.connect does, asking for the passwords of the workbooks among its files. */
export const connect = (
  request: MessageInitShape<typeof ConnectRequestSchema>,
  options?: CallOptions,
): Promise<Opened> =>
  unlocking((filePasswords) => client.connect({ ...request, filePasswords }, options));
