import { useMutation } from "@tanstack/react-query";
import { useNavigate } from "react-router";

import { notify } from "~/components/toast";
import type { DataFile, OpenFile } from "~/gen/dbselect/v1/files_pb";
import { client, errorMessage } from "~/lib/api";
import { refreshSession } from "~/lib/session";
import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";
import { fileName } from "./model";
import { useSetFiles } from "./open";

/** FileActions are what is done with one file of a workspace, none of which touches the file. */
export interface FileActions {
  /** reopen reads the file again as it is on disk now. */
  reopen: () => Promise<unknown>;
  readAs: (file: DataFile) => Promise<unknown>;
  close: () => void;
}

/** RowsFile is the file a table's rows are read from, and what its pane does with it. */
export interface RowsFile extends FileActions {
  file: OpenFile;
  onReadAs: () => void;
}

/** useFileActions are the actions of a table's file, by the file's path. */
export function useFileActions(schema: string, table: string, path: string): FileActions {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const setFiles = useSetFiles();
  const files = connection.files?.files ?? [];
  const closing = useMutation({
    mutationFn: async () => {
      const left = files.filter((f) => f.path !== path);
      if (left.length > 0) {
        const next = store.closeTable(schema, table);
        await navigate(next ? tabHref(connection.id, next) : `/c/${connection.id}`);
        await setFiles(connection, left);
      } else {
        await client.disconnect({ connectionId: connection.id });
        await refreshSession();
        await navigate("/connect", { viewTransition: true });
      }
    },
    onSuccess: () => notify(`Closed ${fileName(path)}`),
    onError: (err) => notify(errorMessage(err), "danger", 6000),
  });
  return {
    reopen: () => setFiles(connection, files),
    readAs: (file) =>
      setFiles(
        connection,
        files.map((f) => (f.path === file.path ? file : f)),
      ),
    close: () => closing.mutate(),
  };
}
