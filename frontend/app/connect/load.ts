import { Code, ConnectError } from "@connectrpc/connect";
import { redirect } from "react-router";

import { Engine, PasswordStore } from "~/gen/dbselect/v1/connection_pb";
import { client, configClient } from "~/lib/api";
import { fetchEngines, fetchSavedConnections, fetchSession } from "~/lib/session";
import { fetchSettings } from "~/lib/settings";
import { copyName, newDraft, withEngine, type Draft } from "./draft";
import { draftOf, pathsOf, withFiles } from "./entry";

/**
 * toldDump is the draft of a saved connection with whether its file is a dump, which only the file says. Several are one
 * where each is: the files of a striped backup.
 */
async function toldDump(draft: Draft): Promise<Draft> {
  const asked = pathsOf(draft.files);
  if (draft.engine !== Engine.FILES || asked.length === 0) {
    return draft;
  }
  const { paths } = await client.findDumps({ paths: asked });
  return { ...draft, dump: draft.dump || paths.length === asked.length };
}

/**
 * loadForm is the loader of the connection form's two routes. With a name it fills the form from that saved
 * connection: to edit it, or as a copy under a new name. A name that is no longer saved goes back to the list.
 * A new connection, a copy among them, keeps its password in the keyring on a machine that has one; a copy of a
 * connection whose password a command prints keeps the command. With `open`, an open connection to data files, it is
 * filled from those.
 */
export async function loadForm(from: string | null, copy: boolean, open: string | null = null) {
  const session = await fetchSession();
  const [{ connections }, { engines }, settings] = await Promise.all([
    fetchSavedConnections(),
    fetchEngines(),
    fetchSettings(),
  ]);
  const keyring = { available: settings.keyringAvailable, error: settings.keyringError };
  let draft: Draft = newDraft(engines, keyring.available);
  let secretError = "";
  // The data files open now, to be saved as a connection.
  const files = session.connections.find((c) => c.id === open)?.files?.files;
  if (files) {
    draft = withFiles(withEngine(draft, Engine.FILES, engines), files);
  }
  if (from !== null) {
    try {
      const response = await configClient.getSavedConnection({ name: from });
      if (response.connection) {
        draft = await toldDump(draftOf(response.connection, engines));
      }
      secretError = response.secretError;
    } catch (error) {
      if (error instanceof ConnectError && error.code === Code.NotFound) {
        throw redirect("/connect");
      }
      throw error;
    }
    if (copy) {
      draft.name = copyName(
        from,
        connections.map((c) => c.name),
      );
      if (keyring.available && draft.passwordStore !== PasswordStore.COMMAND) {
        draft.passwordStore = PasswordStore.KEYRING;
      }
    }
  }
  return {
    engines,
    draft,
    keyring,
    secretError,
    hasSaved: connections.length > 0,
    open: session.connections.length,
  };
}
