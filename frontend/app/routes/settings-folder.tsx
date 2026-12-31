import { useQuery } from "@tanstack/react-query";

import { FolderStatus } from "~/gen/dbselect/v1/folder_pb";
import { queryClient } from "~/lib/api";
import { folderQuery, useFolder } from "~/lib/folder";
import { fetchSavedConnections } from "~/lib/session";
import { countOf } from "~/lib/text";
import { ChooseFolder, FolderKinds, FolderMending } from "~/settings/folder";
import { GoBack, MoveIntoFolder } from "~/settings/folder-move";
import { SettingsHead } from "~/settings/row";

export async function clientLoader() {
  await Promise.all([
    queryClient.fetchQuery(folderQuery).catch(() => undefined),
    fetchSavedConnections().catch(() => undefined),
  ]);
  return null;
}

/** SettingsFolder is the Folder page: the folder that keeps what is saved as files, and the way there and back. */
export default function SettingsFolder() {
  const { data } = useQuery(folderQuery);
  const folder = useFolder();
  const files =
    (folder?.queryCount ?? 0) + (folder?.chartCount ?? 0) + (folder?.dashboardCount ?? 0);
  const status = !folder ? (
    <span className="chip chip-quiet">not used</span>
  ) : folder.status === FolderStatus.MISSING ? (
    <span className="chip chip-danger">missing</span>
  ) : folder.status === FolderStatus.READ_ONLY ? (
    <span className="chip chip-warning">read-only</span>
  ) : (
    <span className="chip">{countOf(files, "file")}</span>
  );
  if (!data) {
    return null;
  }
  return (
    <div className="settings-body">
      <SettingsHead title="Folder" status={status}>
        Keep saved queries, charts, and dashboards as files in a folder of yours, usually a Git
        repository, so they can be reviewed, shared, and restored. No connection, host, or password
        is ever written there.
      </SettingsHead>
      <div className="steps">
        <ChooseFolder key={folder?.path ?? ""} folder={folder} />
        {folder && <MoveIntoFolder folder={folder} />}
        {folder && <GoBack folder={folder} files={files} />}
      </div>
      {folder && <FolderMending folder={folder} />}
      {folder && <FolderKinds folder={folder} />}
    </div>
  );
}
