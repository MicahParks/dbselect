import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faEllipsisVertical } from "@fortawesome/sharp-solid-svg-icons/faEllipsisVertical";
import { faPen } from "@fortawesome/sharp-solid-svg-icons/faPen";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import type { SavedConnection } from "~/gen/dbselect/v1/connection_pb";
import type { DatabaseList } from "~/gen/dbselect/v1/database_list_pb";
import { databaseListClient, errorMessage } from "~/lib/api";
import { useFocusOnMount } from "~/lib/autofocus";
import {
  databaseListsQuery,
  heldIn,
  listedAs,
  offeredLists,
  refreshDatabaseLists,
} from "~/lib/database-lists";
import { selectedValue, typed } from "~/lib/events";
import { formatCount } from "~/lib/text";
import { useWorkspace } from "./context";
import { keyOf } from "./many";
import type { DatabaseRef } from "./store";

const NOTHING: DatabaseList[] = [];

/** useOfferedLists is the saved lists of databases a tab of this connection may run on, by name. */
export function useOfferedLists(saved: SavedConnection[] | undefined): DatabaseList[] {
  const { connection } = useWorkspace();
  const lists = useQuery(databaseListsQuery).data?.databaseLists;
  return lists && saved ? offeredLists(lists, saved, connection.engine) : NOTHING;
}

function sameDatabases(a: DatabaseRef[], b: DatabaseRef[]): boolean {
  return a.length === b.length && a.every((ref, i) => keyOf(ref) === keyOf(b[i]!));
}

/**
 * useLists is the picker's saved lists: bar picks one, and saves, renames, and deletes them; confirm is the question
 * a delete asks, drawn beside the picker's dialog.
 */
export function useLists(
  picked: DatabaseRef[],
  saved: SavedConnection[] | undefined,
  onPick: (on: DatabaseRef[]) => void,
): { bar: ReactNode; confirm: ReactNode } {
  const { connection } = useWorkspace();
  const { savedName } = connection;
  const lists = useOfferedLists(saved);
  // The list the tab runs on by now, if any, is the one shown until another is picked: null is none.
  const [opened] = useState(picked);
  const [chosen, setChosen] = useState<string | null>();
  const [naming, setNaming] = useState<"new" | "rename">();
  const [deleting, setDeleting] = useState<DatabaseList>();
  const list =
    chosen === undefined
      ? lists.find((l) => sameDatabases(heldIn(l, savedName), opened))
      : lists.find((l) => l.id === chosen);
  const changed = list !== undefined && !sameDatabases(heldIn(list, savedName), picked);
  const databases = listedAs(picked, savedName);

  const update = useMutation({
    mutationFn: (databaseList: DatabaseList) =>
      databaseListClient.updateDatabaseList({ databaseList }),
    onSuccess: async (_, { id, name }) => {
      setChosen(id);
      await refreshDatabaseLists();
      setNaming(undefined);
      notify(`Saved ${name}`);
    },
  });
  const add = useMutation({
    mutationFn: (name: string) =>
      databaseListClient.createDatabaseList({ databaseList: { name, databases } }),
    onSuccess: async ({ databaseList }) => {
      await refreshDatabaseLists();
      setChosen(databaseList?.id);
      setNaming(undefined);
      notify(`Saved ${databaseList?.name}`);
    },
  });
  const remove = useMutation({
    mutationFn: ({ id }: DatabaseList) => databaseListClient.deleteDatabaseList({ id }),
    onSuccess: async (_, { name }) => {
      setDeleting(undefined);
      await refreshDatabaseLists();
      setChosen(null);
      notify(`Deleted ${name}`);
    },
    onError: (err) => notify(`Not deleted. ${errorMessage(err)}`, "danger", 6000),
  });
  const error = add.error ?? update.error;
  const why =
    picked.length === 0
      ? "Check a database first."
      : databases
        ? ""
        : "This tab's connection is not saved, and a list names saved connections.";
  const name = (next: "new" | "rename" | undefined) => {
    add.reset();
    update.reset();
    setNaming(next);
  };

  return {
    bar: (
      <div className="many-lists">
        <div className="many-lists-bar">
          <wa-select
            size="s"
            label="List"
            placeholder={lists.length > 0 ? "Choose a saved list" : "No saved list"}
            disabled={lists.length === 0}
            value={list?.id ?? ""}
            onInput={(e) => {
              const next = lists.find((l) => l.id === (e.target as WaSelect).value);
              if (next) {
                setChosen(next.id);
                name(undefined);
                onPick(heldIn(next, savedName));
              }
            }}
          >
            {lists.map((l) => (
              <wa-option key={l.id} value={l.id} label={`${l.name} · ${l.databases.length}`}>
                {l.name} · {formatCount(l.databases.length)}
              </wa-option>
            ))}
          </wa-select>
          {list && changed && (
            <>
              <span className="chip chip-highlight">changed</span>
              <wa-button
                size="s"
                appearance="plain"
                disabled={why !== ""}
                loading={update.isPending}
                onClick={() => databases && update.mutate(withDatabases(list, databases))}
              >
                Save
              </wa-button>
            </>
          )}
          <wa-button size="s" appearance="plain" disabled={why !== ""} onClick={() => name("new")}>
            Save as a list…
          </wa-button>
          {list && (
            <wa-dropdown
              placement="bottom-end"
              onwa-select={(e) => {
                if (selectedValue(e) === "rename") {
                  name("rename");
                } else {
                  remove.reset();
                  setDeleting(list);
                }
              }}
            >
              <wa-button slot="trigger" size="s" appearance="plain">
                <FontAwesomeIcon icon={faEllipsisVertical} />
                <span className="wa-visually-hidden">More for the list {list.name}</span>
              </wa-button>
              <wa-dropdown-item value="rename">
                <FontAwesomeIcon slot="icon" icon={faPen} />
                Rename…
              </wa-dropdown-item>
              <wa-dropdown-item value="delete" variant="danger">
                <FontAwesomeIcon slot="icon" icon={faTrash} />
                Delete the list…
              </wa-dropdown-item>
            </wa-dropdown>
          )}
        </div>
        {naming && (
          <NameField
            key={naming}
            name={naming === "rename" ? (list?.name ?? "") : ""}
            label={naming === "rename" ? "Rename" : "Save"}
            busy={add.isPending || update.isPending}
            onName={(next) =>
              naming === "new" ? add.mutate(next) : list && update.mutate({ ...list, name: next })
            }
            onCancel={() => name(undefined)}
          />
        )}
        {picked.length > 0 && why !== "" && <p className="form-note text-quiet">{why}</p>}
        {error && <ErrorCallout title="The list was not saved" error={error} />}
      </div>
    ),
    confirm: (
      <ConfirmDialog
        open={deleting !== undefined}
        title={deleting ? `Delete the list ${deleting.name}?` : "Delete the list?"}
        confirmLabel="Delete"
        busy={remove.isPending}
        onConfirm={() => deleting && remove.mutate(deleting)}
        onCancel={() => setDeleting(undefined)}
      >
        <p style={{ margin: 0 }}>The connections in it are not touched.</p>
      </ConfirmDialog>
    ),
  };
}

function withDatabases(list: DatabaseList, databases: DatabaseRef[]): DatabaseList {
  return {
    ...list,
    databases: databases.map((d) => ({ ...d, $typeName: "dbselect.v1.ListedDatabase" })),
  };
}

function NameField({
  name: initial,
  label,
  busy,
  onName,
  onCancel,
}: {
  name: string;
  label: string;
  busy: boolean;
  onName: (name: string) => void;
  onCancel: () => void;
}) {
  const [name, setName] = useState(initial);
  const field = useFocusOnMount<WaInput>();
  return (
    <form
      className="many-lists-bar"
      onSubmit={(event) => {
        event.preventDefault();
        if (name.trim() !== "" && !busy) {
          onName(name.trim());
        }
      }}
    >
      <wa-input
        ref={field}
        size="s"
        label="Name of the list"
        value={name}
        onInput={(e) => setName(typed(e))}
      />
      <wa-button size="s" type="submit" disabled={name.trim() === ""} loading={busy}>
        {label}
      </wa-button>
      <wa-button size="s" appearance="plain" onClick={onCancel}>
        Cancel
      </wa-button>
    </form>
  );
}
