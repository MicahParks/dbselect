import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import type { SavedQuery } from "~/gen/dbselect/v1/saved_query_pb";
import { errorMessage, savedQueryClient } from "~/lib/api";
import { useFocusOnMount } from "~/lib/autofocus";
import { own, typed } from "~/lib/events";
import { refreshSavedQueries, savedQueriesQuery } from "~/lib/saved-queries";
import { countOf } from "~/lib/text";
import { useWorkspace } from "./context";
import type { QueryTab } from "./store";

const SHOWN = 6;

/**
 * useSaveQuery is a query tab's Save and Save as. Save overwrites the saved query the tab is linked to while their
 * texts differ, or names a new one; Save as names another, the linked one's name and " (copy)" to start. naming is
 * the name the Save query dialog opens with, null while it is shut.
 */
export function useSaveQuery(tab: QueryTab) {
  const linked = useQuery(savedQueriesQuery).data?.savedQueries.find((q) => q.id === tab.savedId);
  const edited = linked !== undefined && linked.sql !== tab.sql;
  const empty = tab.sql.trim() === "";
  const [naming, setNaming] = useState<string | null>(null);
  const overwrite = useMutation({
    mutationFn: (q: SavedQuery) =>
      savedQueryClient.updateSavedQuery({ savedQuery: { ...q, sql: tab.sql } }),
    onSuccess: async (_, q) => {
      await refreshSavedQueries();
      notify(`Saved ${q.name}`);
    },
    onError: (err) => notify(`Not saved. ${errorMessage(err)}`, "danger", 6000),
  });
  const why = empty
    ? "nothing to save"
    : linked && !edited
      ? "saved as it is"
      : linked
        ? "over the saved query"
        : "as a saved query";
  const savable = !empty && (linked === undefined || edited);
  const save = () => {
    if (empty || overwrite.isPending) {
      return;
    }
    if (!linked) {
      setNaming("");
    } else if (edited) {
      overwrite.mutate(linked);
    }
  };
  const saveAs = () => linked && setNaming(`${linked.name} (copy)`);
  return {
    linked,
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
  const [name, setName] = useState(initialName);
  const field = useFocusOnMount<WaInput>();
  const [everywhere, setEverywhere] = useState(connection.savedName === "");
  const save = useMutation({
    mutationFn: () =>
      savedQueryClient.createSavedQuery({
        savedQuery: { name: name.trim(), connection: everywhere ? "" : connection.savedName, sql },
      }),
    onSuccess: async ({ savedQuery }) => {
      await refreshSavedQueries();
      if (savedQuery) {
        notify(`Saved ${savedQuery.name}`);
        onSaved(savedQuery);
      }
    },
  });
  const submit = () => {
    if (name.trim() !== "" && !save.isPending) {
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
            Kept in dbSelect's config file and listed under Saved in the sidebar.
          </span>
        </wa-input>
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
        disabled={name.trim() === ""}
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
