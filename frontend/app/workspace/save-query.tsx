import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { Code, ConnectError } from "@connectrpc/connect";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";

import { isAcross } from "~/across/model";
import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import { FileState, FolderStatus } from "~/gen/dbselect/v1/folder_pb";
import type { SavedQuery } from "~/gen/dbselect/v1/saved_query_pb";
import { errorMessage, savedQueryClient } from "~/lib/api";
import { useFocusOnMount } from "~/lib/autofocus";
import { own, typed } from "~/lib/events";
import { fileName, isFileId, useFolder } from "~/lib/folder";
import { refreshSavedQueries, savedQueriesQuery } from "~/lib/saved-queries";
import { countOf } from "~/lib/text";
import { useWorkspace } from "./context";
import { usePlace } from "./place";
import type { QueryTab } from "./store";

const SHOWN = 6;

/**
 * useSaveQuery is a query tab's Save and Save as. Save overwrites the saved query the tab is linked to while their
 * texts differ, or names a new one; Save as names another, the linked one's name and " (copy)" to start. naming is
 * the name the Save query dialog opens with, null while it is shut. A query of the folder is saved over the file as it
 * was read: one that changed since asks first, which asking says.
 */
export function useSaveQuery(tab: QueryTab) {
  const { store } = useWorkspace();
  const folder = useFolder();
  const linked = useQuery(savedQueriesQuery).data?.savedQueries.find((q) => q.id === tab.savedId);
  const edited = linked !== undefined && linked.sql !== tab.sql;
  const empty = tab.sql.trim() === "";
  const [naming, setNaming] = useState<string | null>(null);
  const [asking, setAsking] = useState(false);
  const file = linked?.file;
  // The file holds neither what this tab read nor what it holds now.
  const changed =
    linked !== undefined &&
    file !== undefined &&
    edited &&
    tab.base !== undefined &&
    tab.base !== linked.sql;
  const fixed =
    tab.savedId === undefined || !isFileId(tab.savedId)
      ? undefined
      : folder?.status === FolderStatus.READ_ONLY
        ? "the folder is read-only"
        : folder?.status === FolderStatus.MISSING
          ? "the folder is not there"
          : file?.state === FileState.NEWER
            ? "a newer dbSelect wrote this file, and saving it here could drop what this version does not know"
            : file?.state === FileState.UNREAD
              ? "the file was not read"
              : undefined;
  const overwrite = useMutation({
    mutationFn: (q: SavedQuery) =>
      savedQueryClient.updateSavedQuery({ savedQuery: { ...q, sql: tab.sql } }),
    onSuccess: async ({ savedQuery: now }, q) => {
      setAsking(false);
      if (now?.file) {
        // A file that was mended was read as its whole text, and is a query again.
        const mended = q.file?.state !== FileState.UNSPECIFIED;
        store.updateQuery(tab.id, { base: now.sql, ...(mended ? { sql: now.sql } : {}) });
      }
      await refreshSavedQueries();
      notify(`Saved ${now?.name ?? q.name}`);
    },
    onError: async (err) => {
      setAsking(false);
      if (err instanceof ConnectError && err.code === Code.Aborted) {
        await refreshSavedQueries();
      }
      notify(`Not saved. ${errorMessage(err)}`, "danger", 6000);
    },
  });
  const why = fixed
    ? fixed
    : empty
      ? "nothing to save"
      : linked && !edited
        ? "saved as it is"
        : linked
          ? file
            ? `over ${fileName(file.path)}`
            : "over the saved query"
          : "as a saved query";
  const savable = !empty && fixed === undefined && (linked === undefined || edited);
  const save = () => {
    if (!savable || overwrite.isPending) {
      return;
    }
    if (!linked) {
      setNaming(tab.lost === undefined ? "" : tab.title);
    } else if (changed) {
      setAsking(true);
    } else if (edited) {
      overwrite.mutate(linked);
    }
  };
  const saveAs = () => linked && setNaming(`${linked.name} (copy)`);
  return {
    linked,
    changed,
    asking,
    setAsking,
    overwrite: () => linked && overwrite.mutate(linked),
    savable,
    why,
    overwriting: overwrite.isPending,
    save,
    saveAs,
    naming,
    setNaming,
  };
}

/**
 * SaveQueryDialog saves a query tab's text as a new saved query, under a name, for this connection or for every
 * one. A connection opened with Connect once has no saved name, so its queries are every connection's.
 */
export function SaveQueryDialog({
  sql,
  name: initialName,
  onSaved,
  onClose,
}: {
  sql: string;
  name: string;
  onSaved: (saved: SavedQuery) => void;
  onClose: () => void;
}) {
  const { connection } = useWorkspace();
  const listed = useQuery(savedQueriesQuery).data?.savedQueries ?? [];
  const [name, setName] = useState(initialName);
  const field = useFocusOnMount<WaInput>();
  const [everywhere, setEverywhere] = useState(connection.savedName === "");
  const [saving, setSaving] = useState(false);
  const placing = usePlace(
    "queries",
    name,
    listed.map((q) => q.id),
    saving,
  );
  const save = useMutation({
    onMutate: () => setSaving(true),
    onSettled: () => setSaving(false),
    mutationFn: async () => {
      const place = await placing.place();
      return savedQueryClient.createSavedQuery({
        savedQuery: {
          name: name.trim(),
          connection: place || everywhere ? "" : connection.savedName,
          across: isAcross(connection),
          sql,
        },
        place,
      });
    },
    onSuccess: async ({ savedQuery }) => {
      await refreshSavedQueries();
      if (savedQuery) {
        notify(`Saved ${savedQuery.name}`);
        onSaved(savedQuery);
      }
    },
  });
  const submit = () => {
    if (name.trim() !== "" && !placing.refused && !save.isPending) {
      save.mutate();
    }
  };
  const lines = sql.trimEnd().split("\n");
  const shown = lines.slice(0, SHOWN);
  return (
    <wa-dialog
      className="save-query"
      label="Save query"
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
        <wa-input
          ref={field}
          label="Name"
          value={name}
          disabled={save.isPending}
          onInput={(e) => setName(typed(e))}
        >
          <span slot="hint">
            {placing.hint ??
              "Kept in dbSelect's config file and listed under Saved in the sidebar."}
          </span>
        </wa-input>
        {placing.fields ??
          (isAcross(connection) ? (
            <p className="form-note text-quiet">
              Offered wherever a query across connections is written.
            </p>
          ) : (
            <wa-switch
              checked={everywhere}
              disabled={connection.savedName === "" || save.isPending}
              onInput={(e) => setEverywhere((e.target as WaSwitch).checked)}
            >
              Every connection
              <span slot="hint">
                {connection.savedName === ""
                  ? "This connection was opened without saving it, so the query is offered on every connection."
                  : everywhere
                    ? "Offered on every connection."
                    : `Offered on ${connection.savedName} alone.`}
              </span>
            </wa-switch>
          ))}
        <div className="save-query-text">
          <span className="eyebrow">What is saved · {countOf(lines.length, "line")}</span>
          <pre className="save-query-sql">{shown.join("\n")}</pre>
          {lines.length > SHOWN && (
            <span className="form-note text-quiet">
              and {countOf(lines.length - SHOWN, "more line")}
            </span>
          )}
        </div>
        {save.error && <ErrorCallout title="The query was not saved" error={save.error} />}
      </form>
      <wa-button slot="footer" appearance="plain" disabled={save.isPending} onClick={onClose}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        className="cta"
        disabled={name.trim() === "" || placing.refused}
        loading={save.isPending}
        onClick={submit}
      >
        <span slot="start">
          <FontAwesomeIcon icon={faFloppyDisk} />
        </span>
        Save
      </wa-button>
    </wa-dialog>
  );
}
