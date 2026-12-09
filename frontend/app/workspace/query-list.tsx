import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faEllipsisVertical } from "@fortawesome/sharp-solid-svg-icons/faEllipsisVertical";
import { faFileCode } from "@fortawesome/sharp-solid-svg-icons/faFileCode";
import { faPen } from "@fortawesome/sharp-solid-svg-icons/faPen";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import type { SavedQuery } from "~/gen/dbselect/v1/saved_query_pb";
import { errorMessage, savedQueryClient } from "~/lib/api";
import { useFocusOnMount } from "~/lib/autofocus";
import { own, selectedValue, typed } from "~/lib/events";
import { offeredOn, refreshSavedQueries, savedQueriesQuery } from "~/lib/saved-queries";
import { useWorkspace } from "./context";
import { SideList } from "./side-list";
import { queryHref, useTabs } from "./store";

/** useOfferedQueries is the saved queries offered on this connection: its own and every connection's, by name. */
export function useOfferedQueries(): SavedQuery[] {
  const { connection } = useWorkspace();
  return offeredOn(useQuery(savedQueriesQuery).data?.savedQueries ?? [], connection.savedName);
}

/**
 * QueryList is the sidebar's saved queries offered on this connection: its own and every connection's. A row
 * opens the query in the tab linked to it; its menu renames and deletes it.
 */
export function QueryList() {
  const { connection, store } = useWorkspace();
  // Read so each row's link follows the tabs opened, closed, and linked.
  useTabs(store);
  const queries = useOfferedQueries();
  const [renaming, setRenaming] = useState<SavedQuery | null>(null);
  const [deleting, setDeleting] = useState<SavedQuery | null>(null);
  const remove = useMutation({
    mutationFn: (q: SavedQuery) => savedQueryClient.deleteSavedQuery({ id: q.id }),
    onSuccess: async (_, q) => {
      setDeleting(null);
      await refreshSavedQueries();
      notify(`Deleted ${q.name}`);
    },
    onError: (err) => notify(`Not deleted. ${errorMessage(err)}`, "danger", 6000),
  });
  return (
    <>
      <SideList
        label="Queries"
        items={queries.map((q) => ({
          id: q.id,
          title: q.name,
          href: queryHref(connection.id, store.savedTabId(q.id)),
          icon: faFileCode,
          badge: q.connection === "" ? "all" : undefined,
          open: () => store.openSaved(q),
          menu: (
            <wa-dropdown
              placement="bottom-end"
              onwa-select={(e) => {
                const value = selectedValue(e);
                if (value === "rename") {
                  setRenaming(q);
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
              <wa-dropdown-item value="rename">
                <FontAwesomeIcon slot="icon" icon={faPen} />
                Rename…
              </wa-dropdown-item>
              <wa-dropdown-item value="delete" variant="danger">
                <FontAwesomeIcon slot="icon" icon={faTrash} />
                Delete…
              </wa-dropdown-item>
            </wa-dropdown>
          ),
        }))}
      />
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
          The saved query leaves dbSelect's config file. A tab it is open in keeps its text.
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
