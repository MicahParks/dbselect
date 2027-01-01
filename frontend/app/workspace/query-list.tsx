import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCopy } from "@fortawesome/sharp-solid-svg-icons/faCopy";
import { faEllipsisVertical } from "@fortawesome/sharp-solid-svg-icons/faEllipsisVertical";
import { faFileCode } from "@fortawesome/sharp-solid-svg-icons/faFileCode";
import { faFolderArrowDown } from "@fortawesome/sharp-solid-svg-icons/faFolderArrowDown";
import { faFolderOpen } from "@fortawesome/sharp-solid-svg-icons/faFolderOpen";
import { faPen } from "@fortawesome/sharp-solid-svg-icons/faPen";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Link, useNavigate } from "react-router";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import { FileState, FolderStatus } from "~/gen/dbselect/v1/folder_pb";
import type { SavedQuery } from "~/gen/dbselect/v1/saved_query_pb";
import { errorMessage, folderClient, savedQueryClient } from "~/lib/api";
import { useFocusOnMount } from "~/lib/autofocus";
import { own, selectedValue, typed } from "~/lib/events";
import { pathFor, refreshSaved, stateBadge, subfolderOf, takenBy, useFolder } from "~/lib/folder";
import { offeredOn, refreshSavedQueries, savedQueriesQuery } from "~/lib/saved-queries";
import { useWorkspace } from "./context";
import { filed } from "./filed";
import { SubfolderField } from "./place";
import { type SideItem, SideList } from "./side-list";
import { queryHref, useTabs } from "./store";

const READ = FileState.UNSPECIFIED;

/** useOfferedQueries is the saved queries offered on this connection: its own and every connection's, by name. */
export function useOfferedQueries(): SavedQuery[] {
  const { connection } = useWorkspace();
  return offeredOn(useQuery(savedQueriesQuery).data?.savedQueries ?? [], connection);
}

/**
 * QueryList is the sidebar's saved queries offered on this connection: its own and every connection's. A row
 * opens the query in the tab linked to it; its menu renames and deletes it. The folder's are under their subfolders,
 * then the ones still in the config file, then those of kinds no connection here has.
 */
export function QueryList() {
  const { connection, store } = useWorkspace();
  // Read so each row's link follows the tabs opened, closed, and linked.
  useTabs(store);
  const queries = useOfferedQueries();
  const all = useQuery(savedQueriesQuery).data?.savedQueries ?? [];
  const folder = useFolder();
  const navigate = useNavigate();
  const [renaming, setRenaming] = useState<SavedQuery | null>(null);
  const [moving, setMoving] = useState<{ query: SavedQuery; field: "name" | "folder" } | null>(
    null,
  );
  const [deleting, setDeleting] = useState<SavedQuery | null>(null);
  const remove = useMutation({
    mutationFn: (q: SavedQuery) =>
      savedQueryClient.deleteSavedQuery({ id: q.id, revision: q.file?.revision }),
    onSuccess: async (_, q) => {
      setDeleting(null);
      await refreshSavedQueries();
      notify(`Deleted ${q.name}`);
    },
    onError: (err) => notify(`Not deleted. ${errorMessage(err)}`, "danger", 6000),
  });
  // A folder that cannot be written keeps its files as they are.
  const fixed = folder !== undefined && folder.status !== FolderStatus.READY;
  const itemOf = (q: SavedQuery): SideItem => ({
    id: q.id,
    title: q.name,
    hint: q.file?.path,
    href: queryHref(connection.id, store.savedTabId(q.id)),
    icon: faFileCode,
    badge: q.file
      ? (stateBadge(q.file) ??
        (q.file.kind !== "" && q.file.connections.length === 0
          ? { text: q.file.kind, tone: "quiet" }
          : undefined))
      : folder
        ? { text: "config" }
        : q.connection === "" && !q.across
          ? { text: "all" }
          : undefined,
    open: () => store.openSaved(q),
    menu: (
      <wa-dropdown
        placement="bottom-end"
        onwa-select={(e) => {
          const value = selectedValue(e);
          if (value === "rename" && !q.file) {
            setRenaming(q);
          } else if (value === "rename" || value === "move") {
            setMoving({ query: q, field: value === "rename" ? "name" : "folder" });
          } else if (value === "copy") {
            void navigator.clipboard.writeText(q.id).then(
              () => notify("Copied the path"),
              () => notify("The path was not copied", "danger", 6000),
            );
          } else if (value === "into") {
            void navigate("/settings/folder", { viewTransition: true });
          } else if (value === "delete") {
            remove.reset();
            setDeleting(q);
          }
        }}
      >
        <wa-button slot="trigger" size="s" appearance="plain" className="side-menu">
          <FontAwesomeIcon icon={faEllipsisVertical} />
          <span className="wa-visually-hidden">Saved query {q.name}</span>
        </wa-button>
        <wa-dropdown-item value="rename" disabled={q.file && (fixed || q.file.state !== READ)}>
          <FontAwesomeIcon slot="icon" icon={faPen} fixedWidth />
          Rename…
        </wa-dropdown-item>
        {q.file && (
          <>
            <wa-dropdown-item value="move" disabled={fixed || q.file.state !== READ}>
              <FontAwesomeIcon slot="icon" icon={faFolderOpen} fixedWidth />
              Move to…
            </wa-dropdown-item>
            <wa-dropdown-item value="copy">
              <FontAwesomeIcon slot="icon" icon={faCopy} fixedWidth />
              Copy path
            </wa-dropdown-item>
          </>
        )}
        {folder && !q.file && (
          <wa-dropdown-item value="into">
            <FontAwesomeIcon slot="icon" icon={faFolderArrowDown} fixedWidth />
            Move into the folder…
          </wa-dropdown-item>
        )}
        <wa-dropdown-item value="delete" variant="danger" disabled={q.file && fixed}>
          <FontAwesomeIcon slot="icon" icon={faTrash} fixedWidth />
          Delete…
        </wa-dropdown-item>
      </wa-dropdown>
    ),
  });
  const { top, groups } = filed("queries", queries, itemOf, folder !== undefined);
  // A file of a kind no connection here has is offered on none, and is still to be found.
  const others = all.filter((q) => q.file?.kind && q.file.connections.length === 0);
  if (others.length > 0) {
    groups.push({
      key: "queries:others",
      label: "Other kinds",
      shut: true,
      items: others.map(itemOf),
    });
  }
  return (
    <>
      <SideList
        label="Queries"
        items={top}
        groups={groups}
        status={
          folder && (
            <span className="side-list-status">
              {folder.status === FolderStatus.READ_ONLY && (
                <span className="chip chip-quiet">read-only</span>
              )}
              <wa-button size="s" appearance="plain" onClick={() => void refreshSaved()}>
                <FontAwesomeIcon icon={faArrowsRotate} />
                <span className="wa-visually-hidden">Read the folder again</span>
              </wa-button>
            </span>
          )
        }
      />
      {folder?.status === FolderStatus.MISSING && (
        <div className="side-missing" role="status">
          <span className="chip chip-danger">folder missing</span>
          <span>
            <span className="mono">{folder.path}</span> is not there. Nothing was deleted.
          </span>
          <Link to="/settings/folder" viewTransition>
            Settings
          </Link>
        </div>
      )}
      {moving && (
        <MoveFileDialog
          query={moving.query}
          field={moving.field}
          subfolders={folder?.subfolders ?? []}
          there={all.map((q) => q.id)}
          onMoved={(id, name) => store.moved("query", moving.query.id, id, name)}
          onClose={() => setMoving(null)}
        />
      )}
      {renaming && <RenameDialog query={renaming} onClose={() => setRenaming(null)} />}
      <ConfirmDialog
        open={deleting !== null}
        title={deleting ? `Delete ${deleting.name}` : "Delete"}
        confirmLabel="Delete"
        busy={remove.isPending}
        onConfirm={() => deleting && remove.mutate(deleting)}
        onCancel={() => setDeleting(null)}
      >
        <p style={{ margin: 0 }}>
          {deleting?.file ? (
            <>
              The file <span className="mono">{deleting.id}</span> is deleted from the folder.
            </>
          ) : (
            "The saved query leaves dbSelect's config file."
          )}{" "}
          A tab it is open in keeps its text.
        </p>
      </ConfirmDialog>
    </>
  );
}

function RenameDialog({ query, onClose }: { query: SavedQuery; onClose: () => void }) {
  const [name, setName] = useState(query.name);
  const field = useFocusOnMount<WaInput>();
  const rename = useMutation({
    mutationFn: () =>
      savedQueryClient.updateSavedQuery({ savedQuery: { ...query, name: name.trim() } }),
    onSuccess: async () => {
      await refreshSavedQueries();
      onClose();
    },
  });
  const submit = () => {
    if (name.trim() !== "" && !rename.isPending) {
      rename.mutate();
    }
  };
  return (
    <wa-dialog label="Rename saved query" open light-dismiss onwa-after-hide={own(onClose)}>
      <form
        className="wa-stack wa-gap-m"
        onSubmit={(event) => {
          event.preventDefault();
          submit();
        }}
      >
        <wa-input ref={field} label="Name" value={name} onInput={(e) => setName(typed(e))} />
        {rename.error && <ErrorCallout title="The query was not renamed" error={rename.error} />}
      </form>
      <wa-button slot="footer" appearance="plain" onClick={onClose}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        disabled={name.trim() === ""}
        loading={rename.isPending}
        onClick={submit}
      >
        Rename
      </wa-button>
    </wa-dialog>
  );
}

/** MoveFileDialog renames a query kept in the folder, which renames its file, or moves the file to a subfolder. */
function MoveFileDialog({
  query,
  field,
  subfolders,
  there,
  onMoved,
  onClose,
}: {
  query: SavedQuery;
  field: "name" | "folder";
  subfolders: string[];
  /** there are the paths the folder's queries have. */
  there: string[];
  onMoved: (id: string, name: string) => void;
  onClose: () => void;
}) {
  const [name, setName] = useState(query.name);
  const [subfolder, setSubfolder] = useState(subfolderOf(query.id));
  const input = useFocusOnMount<WaInput>();
  // A name kept keeps its file's name, whoever gave it.
  const made = pathFor("queries", name, subfolder);
  const path =
    name.trim() === query.name && made !== ""
      ? made.replace(/[^/]*$/, query.id.slice(query.id.lastIndexOf("/") + 1))
      : made;
  const taken =
    path === query.id
      ? ""
      : takenBy(
          path,
          there.filter((id) => id !== query.id),
        );
  const unchanged = path === query.id && name.trim() === query.name;
  const move = useMutation({
    mutationFn: () =>
      folderClient.moveQueryFile({
        id: query.id,
        revision: query.file?.revision,
        name: name.trim(),
        subfolder,
      }),
    onSuccess: async ({ id }) => {
      onMoved(id, name.trim());
      await refreshSaved();
      onClose();
    },
  });
  const able = path !== "" && taken === "" && !unchanged;
  const submit = () => {
    if (able && !move.isPending) {
      move.mutate();
    }
  };
  return (
    <wa-dialog
      label={field === "name" ? "Rename saved query" : "Move saved query"}
      open
      light-dismiss
      onwa-after-hide={own(onClose)}
    >
      <form
        className="wa-stack wa-gap-m"
        onSubmit={(event) => {
          event.preventDefault();
          submit();
        }}
      >
        {field === "name" ? (
          <wa-input ref={input} label="Name" value={name} onInput={(e) => setName(typed(e))} />
        ) : (
          <SubfolderField value={subfolder} subfolders={subfolders} onChange={setSubfolder} />
        )}
        <p className="form-note text-quiet file-line">
          {path === "" ? (
            <span className="field-error">Give it a letter or a digit.</span>
          ) : taken !== "" ? (
            <span className="field-error">{taken}</span>
          ) : (
            <>
              The file becomes <span className="mono">{path}</span>
            </>
          )}
        </p>
        {move.error && <ErrorCallout title="The file was not moved" error={move.error} />}
      </form>
      <wa-button slot="footer" appearance="plain" onClick={onClose}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        disabled={!able}
        loading={move.isPending}
        onClick={submit}
      >
        {field === "name" ? "Rename" : "Move"}
      </wa-button>
    </wa-dialog>
  );
}
