import "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import type WaCombobox from "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { type ReactNode, useState } from "react";

import { isAcross } from "~/across/model";
import { FolderStatus } from "~/gen/dbselect/v1/folder_pb";
import { configClient, folderClient, queryClient } from "~/lib/api";
import { engineName } from "~/lib/engine";
import { typed } from "~/lib/events";
import {
  bearable,
  type Dir,
  fileName,
  pathFor,
  type PlaceInit,
  takenBy,
  useFolder,
} from "~/lib/folder";
import { useSavedConnections } from "~/lib/session";
import { useWorkspace } from "./context";

/** SubfolderField picks one of the folder's subfolders, or names a new one. Empty is the top. */
export function SubfolderField({
  value,
  subfolders,
  disabled,
  onChange,
}: {
  value: string;
  subfolders: string[];
  disabled?: boolean;
  onChange: (value: string) => void;
}) {
  return (
    <wa-combobox
      label="Folder"
      className="mono-value"
      placeholder="The top of the folder"
      allow-custom-value
      disabled={disabled}
      inputValue={value}
      onInput={(e) => onChange((e.target as WaCombobox).inputValue)}
    >
      {subfolders.map((subfolder, i) => (
        <wa-option key={subfolder} value={`s${i}`}>
          {subfolder}
        </wa-option>
      ))}
    </wa-combobox>
  );
}

/** Placing is where a dialog's new file goes, for the dialog to draw and to send. */
interface Placing {
  /** filed is a folder that takes the file. Where it is false the config file keeps it. */
  filed: boolean;
  /** hint stands under the name: the file it makes, or that the folder cannot be written. */
  hint: ReactNode;
  fields: ReactNode;
  /** refused is a name or a kind the file cannot have. */
  refused: boolean;
  /** place answers the request's place, and first gives the connection the kind that was typed. */
  place: () => Promise<PlaceInit | undefined>;
}

/** usePlace is where a new query, chart, or dashboard goes once a folder is set: its subfolder, and what it is for. */
export function usePlace(dir: Dir, name: string, there: string[], busy: boolean): Placing {
  const { connection } = useWorkspace();
  const folder = useFolder();
  const saved = useSavedConnections().data?.connections.find(
    (c) => c.name === connection.savedName,
  );
  const own = saved?.kind ?? "";
  const [subfolder, setSubfolder] = useState("");
  const [picked, setPicked] = useState<"every" | "kind">();
  const [typedKind, setTypedKind] = useState("");
  const scope = connection.savedName === "" ? "every" : (picked ?? (own === "" ? "every" : "kind"));
  const kind = scope === "every" ? "" : own || typedKind.trim();

  if (!folder) {
    return { filed: false, hint: null, fields: null, refused: false, place: async () => undefined };
  }
  if (folder.status !== FolderStatus.READY) {
    return {
      filed: false,
      hint: (
        <strong>The folder cannot be written, so this is kept in dbSelect's config file.</strong>
      ),
      fields: null,
      refused: false,
      place: async () => undefined,
    };
  }
  const path = pathFor(dir, name, subfolder);
  const taken = takenBy(path, there);
  const named = name.trim() !== "";
  const engine = engineName(connection.engine);
  const across = isAcross(connection);
  return {
    filed: true,
    refused: path === "" || taken !== "" || (scope === "kind" && kind === ""),
    hint: !named ? (
      `Kept as a file in ${folder.path}.`
    ) : path === "" ? (
      <span className="field-error">Give it a letter or a digit.</span>
    ) : taken !== "" ? (
      <span className="field-error">{taken}</span>
    ) : bearable(name) ? (
      <>
        Kept as a file in {folder.path}: <span className="mono file-line">{path}</span>
      </>
    ) : (
      <>
        Saved as <span className="mono file-line">{fileName(path)}</span>: a file's name cannot hold
        : or /. Your name is kept inside the file.
      </>
    ),
    fields: (
      <>
        <SubfolderField
          value={subfolder}
          subfolders={folder.subfolders}
          disabled={busy}
          onChange={setSubfolder}
        />
        <wa-select
          label="For"
          value={scope}
          disabled={busy || connection.savedName === ""}
          onChange={(e) => setPicked((e.target as WaSelect).value as "every" | "kind")}
        >
          <wa-option value="every">
            {across ? "The query across connections" : `Every ${engine} connection`}
          </wa-option>
          <wa-option value="kind">
            {own === "" ? "Connections of a kind" : `Connections of the kind ${own}`}
          </wa-option>
          <span slot="hint">
            {across
              ? "Offered wherever a query across connections is written, to whoever opens the folder."
              : scope === "every"
                ? `Offered on every ${engine} connection of whoever opens the folder.`
                : "Offered on the connections that carry the kind. The file never names a connection."}
          </span>
        </wa-select>
        {scope === "kind" && own === "" && (
          <wa-input
            label="Kind"
            className="mono-value"
            placeholder="billing"
            autocomplete="off"
            spellcheck={false}
            disabled={busy}
            value={typedKind}
            onInput={(e) => setTypedKind(typed(e))}
          >
            <span slot="hint">
              A word for what {connection.savedName} connects to, such as billing. It goes in the
              file in place of the connection's name.
            </span>
          </wa-input>
        )}
      </>
    ),
    place: async () => {
      if (scope === "kind" && own === "") {
        await folderClient.setConnectionKind({ connection: connection.savedName, kind });
        await queryClient.invalidateQueries({ queryKey: ["savedConnections"] });
      }
      return { subfolder, kind, engine: connection.engine };
    },
  };
}

/** defaultPlace is where what is saved with no dialog goes: the top, for the connection's kind where it has one. */
export async function defaultPlace(
  connection: { savedName: string; engine: PlaceInit["engine"] },
  filed: boolean,
): Promise<PlaceInit | undefined> {
  if (!filed) {
    return undefined;
  }
  const { connections } = await configClient.listSavedConnections({});
  const kind = connections.find((c) => c.name === connection.savedName)?.kind ?? "";
  return { subfolder: "", kind, engine: connection.engine };
}
