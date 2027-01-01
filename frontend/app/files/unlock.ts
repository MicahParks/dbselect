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

function answered() {
  if (asked?.busy) {
    asked = null;
    listeners.notify();
  }
}

/**
 * unlockOne opens the one file at a path, asking for its password for as long as locked says that is why it did not
 * open.
 */
export async function unlockOne<T>(
  path: string,
  open: (password: string) => Promise<T>,
  locked: (error: unknown) => boolean,
): Promise<T> {
  let password = "";
  try {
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
  } finally {
    answered();
  }
}

/** unlocking opens files, asking for the password of each workbook that has one while none can be opened without. */
export async function unlocking<T>(open: (passwords: Record<string, string>) => Promise<T>) {
  const passwords: Record<string, string> = {};
  try {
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
  } finally {
    answered();
  }
}

interface Opened {
  connection?: Connection;
  unopenedFiles: UnopenedFile[];
}

/** unlockLeft asks for the password of each workbook that was left out where other files opened, and adds it. */
export async function unlockLeft({ connection, unopenedFiles }: Opened): Promise<Opened> {
  const tried = new Set<string>();
  const givenUp = new Set<string>();
  try {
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
  } finally {
    answered();
  }
}

/** connect opens a connection as client.connect does, asking for the passwords of the workbooks among its files. */
export async function connect(
  request: MessageInitShape<typeof ConnectRequestSchema>,
  options?: CallOptions,
): Promise<Opened> {
  return unlockLeft(
    await unlocking((filePasswords) => client.connect({ ...request, filePasswords }, options)),
  );
}
