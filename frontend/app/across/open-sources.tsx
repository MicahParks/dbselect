import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";

import { PasswordDialog } from "~/connect/password-dialog";
import { ExternalTool, type SavedConnection } from "~/gen/dbselect/v1/connection_pb";
import { client, errorMessage } from "~/lib/api";
import { refreshSession, useSavedConnections } from "~/lib/session";
import { useWorkspace } from "~/workspace/context";
import { refreshSources, useSources } from "./open";

/**
 * useOpenSource opens a saved connection from the query across connections, which then lists its tables. An imported
 * connection is asked for its password first, as the connection list asks.
 */
export function useOpenSource(onOpened?: () => void): {
  open: (name: string) => void;
  /** opening is the name of the connection being opened. */
  opening: string | undefined;
  /** failed is the last one that did not open, and why. */
  failed: { name: string; message: string } | undefined;
  dialog: ReactNode;
} {
  const { connection } = useWorkspace();
  const saved = useSavedConnections().data?.connections ?? [];
  const [asking, setAsking] = useState<SavedConnection>();
  const done = async () => {
    await Promise.all([refreshSession(), refreshSources(connection.id)]);
    onOpened?.();
  };
  const connect = useMutation({
    mutationFn: (name: string) =>
      client.connect({ source: { case: "savedName", value: name }, readOnly: false }),
    onSuccess: done,
  });
  return {
    open(name) {
      const imported = saved.find(
        (c) => c.name === name && c.importedFrom !== ExternalTool.UNSPECIFIED,
      );
      if (imported) {
        setAsking(imported);
      } else {
        connect.mutate(name);
      }
    },
    opening: connect.isPending ? connect.variables : undefined,
    failed:
      connect.isError && connect.variables !== undefined
        ? { name: connect.variables, message: errorMessage(connect.error) }
        : undefined,
    dialog: asking && (
      <PasswordDialog
        key={asking.name}
        connection={asking}
        readOnly={false}
        onOpened={() => void done()}
        onClose={() => setAsking(undefined)}
      />
    ),
  };
}

/**
 * OpenSources offers to open the saved connections a statement names that are not open. One that no query across
 * connections reads gets the reason in place of a button: opening it would change nothing.
 */
export function OpenSources({ names, onOpened }: { names: string[]; onOpened?: () => void }) {
  const { open, opening, failed, dialog } = useOpenSource(onOpened);
  const sources = useSources().data ?? [];
  const why = (name: string) => sources.find((s) => s.name === name)?.unreadable ?? "";
  return (
    <div className="across-open">
      {names
        .filter((name) => why(name) !== "")
        .map((name) => (
          <p key={name} className="across-open-cannot">
            {name} can't be read: {why(name)}.
          </p>
        ))}
      <div className="across-open-buttons">
        {names
          .filter((name) => why(name) === "")
          .map((name) => (
            <wa-button
              key={name}
              size="s"
              appearance="outlined"
              loading={opening === name}
              disabled={opening !== undefined && opening !== name}
              onClick={() => open(name)}
            >
              <span slot="start">
                <FontAwesomeIcon icon={faPlug} />
              </span>
              Open {name}
            </wa-button>
          ))}
      </div>
      {failed && (
        <p className="across-open-failed" role="alert">
          {failed.name} did not open: <span className="mono">{failed.message}</span>
        </p>
      )}
      {dialog}
    </div>
  );
}
