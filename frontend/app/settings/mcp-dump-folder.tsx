import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { clone } from "@bufbuild/protobuf";
import { faFolderOpen } from "@fortawesome/sharp-solid-svg-icons/faFolderOpen";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import { SettingsSchema, type Settings } from "~/gen/dbselect/v1/settings_pb";
import { errorMessage } from "~/lib/api";
import { desktop } from "~/lib/desktop";
import { saveSettings, useSettings } from "~/lib/settings";
import { ApplyRow } from "./apply-row";
import { blamed } from "./fields";

const FOLDER = [{ key: "mcpDumpFolder" }];

/**
 * McpDumpFolder is the one folder the AI clients' dump tool writes in. It is empty until the customer names one,
 * and until then the tool is refused: a dump is the first thing an AI client writes on this machine.
 */
export function McpDumpFolder() {
  const { data } = useSettings();
  return data?.settings ? <Folder settings={data.settings} /> : null;
}

function Folder({ settings }: { settings: Settings }) {
  const saved = settings.mcpDumpFolder;
  const [folder, setFolder] = useState(saved);
  const [flash, setFlash] = useState(0);
  const save = useMutation({
    mutationFn: (mcpDumpFolder: string) =>
      saveSettings(Object.assign(clone(SettingsSchema, settings), { mcpDumpFolder })),
    onSuccess: (response) => {
      const now = response.settings?.mcpDumpFolder ?? "";
      setFolder(now);
      setFlash((n) => n + 1);
      notify(
        now === ""
          ? "AI clients' dump tool is off: it has no folder"
          : `AI clients' dumps go in ${now}`,
      );
    },
  });
  const refusal =
    save.isError && blamed(FOLDER, errorMessage(save.error)) ? errorMessage(save.error) : undefined;
  const pick = desktop()?.pickFolder;
  // A folder chosen in the OS's own dialog is meant: it is saved as it is chosen.
  const browse = async () => {
    const chosen = await pick?.();
    if (chosen) {
      setFolder(chosen);
      save.mutate(chosen);
    }
  };

  return (
    <div className="setting-list dump-folder">
      <ApplyRow
        name="Dump folder"
        hint={
          <>
            The one folder the dump tool writes in for an AI client, on a connection turned on for
            read and write, or for approving each write, where you approve each dump too. Each dump
            is a new file there, and none is ever replaced.{" "}
            <strong>Until a folder is set, the dump tool is refused.</strong>
          </>
        }
        value={folder}
        saved={saved}
        standard=""
        placeholder={pick ? "Choose a folder, or type its path" : "/path/to/a/folder"}
        empty
        applies="the dump folder"
        refusal={refusal}
        busy={save.isPending}
        blocked={false}
        flash={flash}
        marks={
          saved === "" ? (
            <span className="chip chip-quiet">dump tool refused</span>
          ) : (
            <span className="chip chip-success">dump tool allowed</span>
          )
        }
        onChange={(value) => {
          setFolder(value);
          if (save.isError) {
            save.reset();
          }
        }}
        onApply={(value) => save.mutate(value)}
      >
        {pick && (
          <wa-button appearance="outlined" disabled={save.isPending} onClick={() => void browse()}>
            <span slot="start">
              <FontAwesomeIcon icon={faFolderOpen} />
            </span>
            Browse…
          </wa-button>
        )}
      </ApplyRow>
      {save.isError && refusal === undefined && (
        <ErrorCallout
          title="The dump folder was not saved"
          error={save.error}
          onRetry={() => save.mutate(save.variables)}
        />
      )}
    </div>
  );
}
