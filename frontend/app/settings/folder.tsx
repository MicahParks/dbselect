import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faFolderOpen } from "@fortawesome/sharp-solid-svg-icons/faFolderOpen";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import { FileState, type Folder, FolderStatus } from "~/gen/dbselect/v1/folder_pb";
import { errorMessage, folderClient, queryClient } from "~/lib/api";
import { desktop } from "~/lib/desktop";
import { refreshSaved, stateBadge } from "~/lib/folder";
import { useSavedConnections } from "~/lib/session";
import { countOf, listOf } from "~/lib/text";
import { ApplyRow } from "./apply-row";
import { SectionHead } from "./row";
import { Step } from "./step";

/** ChooseFolder is the page's first step: the folder's path, and what was found in it. */
export function ChooseFolder({ folder }: { folder: Folder | undefined }) {
  const saved = folder?.path ?? "";
  const [path, setPath] = useState(saved);
  const [flash, setFlash] = useState(0);
  const set = useMutation({
    mutationFn: (request: { path: string; create?: boolean }) => folderClient.setFolder(request),
    onSuccess: async ({ folder: now }) => {
      setFlash((n) => n + 1);
      await refreshSaved();
      notify(now?.path ? `Saved work can go in ${now.path}` : "No folder is used");
    },
  });
  const pick = desktop()?.pickFolder;
  // A folder chosen in the OS's own dialog is meant: it is saved as it is chosen.
  const browse = async () => {
    const chosen = await pick?.();
    if (chosen) {
      setPath(chosen);
      set.mutate({ path: chosen });
    }
  };
  const refusal = set.isError ? errorMessage(set.error) : undefined;
  const counts = [
    { count: folder?.queryCount ?? 0, one: "query", many: "queries" },
    { count: folder?.chartCount ?? 0, one: "chart" },
    { count: folder?.dashboardCount ?? 0, one: "dashboard" },
  ].filter((c) => c.count > 0);
  return (
    <Step number={1} title="Choose the folder">
      <div className="setting-list">
        <ApplyRow
          name="Folder"
          hint="dbSelect writes .sql and .json files here and never runs Git: commit, pull, and push are yours."
          value={path}
          saved={saved}
          standard=""
          placeholder={pick ? "Choose a folder, or type its path" : "/path/to/a/folder"}
          empty
          applies="the folder"
          refusal={refusal}
          busy={set.isPending}
          blocked={false}
          flash={flash}
          marks={folder?.git && <span className="chip chip-quiet">Git repository</span>}
          onChange={(value) => {
            setPath(value);
            if (set.isError) {
              set.reset();
            }
          }}
          onApply={(value) => set.mutate({ path: value })}
        >
          {pick && (
            <wa-button appearance="outlined" disabled={set.isPending} onClick={() => void browse()}>
              <span slot="start">
                <FontAwesomeIcon icon={faFolderOpen} />
              </span>
              Browse…
            </wa-button>
          )}
        </ApplyRow>
      </div>
      {refusal?.startsWith("There is no folder") && set.variables && (
        <div>
          <wa-button
            size="s"
            appearance="outlined"
            loading={set.isPending}
            onClick={() => set.mutate({ path: set.variables!.path, create: true })}
          >
            Create it
          </wa-button>
        </div>
      )}
      {folder && (
        <p className="step-lead" role="status">
          {folder.status === FolderStatus.READ_ONLY && (
            <strong>
              dbSelect may not write in it. Its files are listed and opened; nothing can be saved,
              renamed, or moved there.{" "}
            </strong>
          )}
          {folder.status === FolderStatus.MISSING ? null : counts.length === 0 ? (
            "No query, chart, or dashboard is in it yet."
          ) : (
            <>
              {listOf(counts.map((c) => countOf(c.count, c.one, c.many)))} in{" "}
              <span className="mono file-line">{folder.path}</span>
            </>
          )}
          {folder.notes.map((note) => (
            <span key={note} className="folder-note">
              {note}
            </span>
          ))}
        </p>
      )}
    </Step>
  );
}

/** FolderMending lists the files with a problem, each with why: not read whole, or a name some systems refuse. */
export function FolderMending({ folder }: { folder: Folder }) {
  if (folder.mending.length === 0) {
    return null;
  }
  return (
    <section className="settings-section" aria-labelledby="mending-title">
      <SectionHead
        id="mending-title"
        title="Files to mend"
        status={<span className="chip">{folder.mending.length}</span>}
      />
      <ul className="file-list">
        {folder.mending.map((file) => (
          <li key={file.path}>
            <span className="file-list-name">
              <span className="mono file-line">{file.path}</span>
              <span
                className={`chip chip-${file.state === FileState.CONFLICT ? "danger" : "warning"}`}
              >
                {stateBadge(file)?.text}
              </span>
            </span>
            <span className="form-note text-quiet file-line">{file.problem}</span>
          </li>
        ))}
      </ul>
    </section>
  );
}

/** FolderKinds lists each kind the files name and no connection here has, and gives it to one. */
export function FolderKinds({ folder }: { folder: Folder }) {
  const connections = useSavedConnections().data?.connections ?? [];
  const use = useMutation({
    mutationFn: ({ connection, kind }: { connection: string; kind: string }) =>
      folderClient.setConnectionKind({ connection, kind }),
    onSuccess: async (_, { connection, kind }) => {
      await Promise.all([
        refreshSaved(),
        queryClient.invalidateQueries({ queryKey: ["savedConnections"] }),
      ]);
      notify(`${connection} is of the kind ${kind}`);
    },
  });
  const unmet = folder.kinds.filter((k) => k.connections.length === 0);
  if (unmet.length === 0) {
    return null;
  }
  return (
    <section className="settings-section" aria-labelledby="kinds-title">
      <SectionHead id="kinds-title" title="Kinds with no connection" />
      <ul className="file-list">
        {unmet.map(({ kind, fileCount }) => (
          <li key={kind} className="kind-row">
            <span className="file-list-text">
              <span className="file-list-name">
                <span className="mono">{kind}</span>
                <span className="chip">{countOf(fileCount, "file")}</span>
              </span>
              <span className="form-note text-quiet">
                {connections.some((c) => c.kind.toLowerCase() === kind.toLowerCase())
                  ? "The connection of this kind is to another database."
                  : "No saved connection here is of this kind."}
              </span>
            </span>
            <wa-select
              label={`Use ${kind} for`}
              className="kind-select label-hidden"
              placeholder="Use it for…"
              value=""
              disabled={connections.length === 0 || use.isPending}
              onChange={(e) => {
                const connection = connections[Number((e.target as WaSelect).value)]?.name;
                if (connection !== undefined) {
                  use.mutate({ connection, kind });
                }
              }}
            >
              {connections.map((c, i) => (
                <wa-option key={c.name} value={String(i)}>
                  {c.name}
                  {c.kind !== "" && ` (now ${c.kind})`}
                </wa-option>
              ))}
            </wa-select>
          </li>
        ))}
      </ul>
      {use.isError && <ErrorCallout title="The kind was not given" error={use.error} />}
    </section>
  );
}
