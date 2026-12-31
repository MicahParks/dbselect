import { create } from "@bufbuild/protobuf";
import { useMutation } from "@tanstack/react-query";
import { useNavigate } from "react-router";

import { notify } from "~/components/toast";
import {
  type DataFile,
  DataFileSchema,
  type OpenFile,
  WorkbookLayoutSchema,
} from "~/gen/dbselect/v1/files_pb";
import { client, errorMessage, queryClient } from "~/lib/api";
import { catalogQuery, refreshSession } from "~/lib/session";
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

/**
 * withSheets is a file read another way. A workbook's other sheets stay as they are, and a sheet given by its name
 * alone is detected again.
 */
function withSheets(before: DataFile, after: DataFile): DataFile {
  const [sheet] = after.workbook?.sheets ?? [];
  if (!sheet) {
    return after;
  }
  const sheets = (before.workbook?.sheets ?? []).filter((s) => s.name !== sheet.name);
  if (sheet.range !== "" || sheet.headerRows !== 0) {
    sheets.push(sheet);
  }
  return create(DataFileSchema, {
    path: before.path,
    workbook: sheets.length > 0 ? create(WorkbookLayoutSchema, { sheets }) : undefined,
  });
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
        const { schemas } = await queryClient.fetchQuery(catalogQuery(connection.id, false));
        const tables = schemas.flatMap((s) => s.relations.filter((r) => r.comment === path));
        // The other sheets of a workbook close with it, the one shown last.
        for (const other of tables.filter((r) => r.name !== table)) {
          store.closeTable(schema, other.name);
        }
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
        files.map((f) => (f.path === file.path ? withSheets(f, file) : f)),
      ),
    close: () => closing.mutate(),
  };
}
