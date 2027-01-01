import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/file-input/file-input.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaFileInput from "@awesome.me/webawesome-pro/dist/components/file-input/file-input.js";
import { isFieldSet } from "@bufbuild/protobuf";
import { faFileImport } from "@fortawesome/sharp-solid-svg-icons/faFileImport";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { Link } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { notify } from "~/components/toast";
import {
  type GuardedSettings,
  GuardedSettingsSchema,
  type PreviewImportResponse,
} from "~/gen/dbselect/v1/config_service_pb";
import { McpAccess, type SavedConnection } from "~/gen/dbselect/v1/connection_pb";
import { joinCommand } from "~/connect/command";
import { configClient } from "~/lib/api";
import { refreshDatabaseLists } from "~/lib/database-lists";
import { accessText } from "~/lib/mcp";
import { licenseSummary, refetchLicense, useLicense } from "~/lib/license";
import { refreshSavedQueries } from "~/lib/saved-queries";
import { refreshSettings } from "~/lib/settings";
import { refreshSnippets } from "~/lib/snippets";
import { countOf, listOf } from "~/lib/text";
import { Pick } from "./pick";
import { SectionHead } from "./row";

const checked = (event: Event) => (event.target as WaCheckbox).checked;

/** A file the server has read, and what of it is ticked to import. */
interface Chosen {
  json: string;
  preview: PreviewImportResponse;
  connections: string[];
  licenseKey: boolean;
  settings: boolean;
  guarded: boolean;
  charts: boolean;
  savedQueries: boolean;
  databaseLists: boolean;
  snippets: boolean;
}

/** importing names what an import of what is ticked saves, for its button's side and its toast. */
function importing(c: Chosen): string[] {
  return [
    c.connections.length === 1 ? "1 connection" : `${c.connections.length} connections`,
    ...(c.charts ? ["its charts and dashboards"] : []),
    ...(c.savedQueries ? ["its saved queries"] : []),
    ...(c.databaseLists ? ["its database lists"] : []),
    ...(c.snippets ? ["its snippets"] : []),
    ...(c.licenseKey ? ["the license"] : []),
    ...(c.settings ? ["the settings"] : []),
    ...(c.guarded ? ["those for programs, AI clients, and questions"] : []),
  ];
}

/** textOf is a config file's text. Bytes that are no UTF-8 would be saved as other characters, in a password too. */
async function textOf(file: File): Promise<string> {
  const bytes = await file.arrayBuffer();
  try {
    return new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    throw new Error("The file isn't in UTF-8. Save it in UTF-8 and choose it again.");
  }
}

/** ImportConfig reads a config file and saves the parts of it that are ticked. */
export function ImportConfig({ onImported }: { onImported: () => void }) {
  const licensed = useLicense().data?.license !== undefined;
  const [chosen, setChosen] = useState<Chosen>();
  // A new key empties the file input once its file has been imported.
  const [round, setRound] = useState(0);

  // The file last read: the inner input's own input event reaches here before the field takes its file, so
  // each choice arrives once with the file before it, which is not read again.
  const last = useRef<File>(undefined);
  const read = useMutation({
    mutationFn: async (file: File) => {
      const json = await textOf(file);
      return { json, preview: await configClient.previewImport({ json }) };
    },
  });
  // Only the latest read is shown: callbacks given to mutate run for its last call alone, so an earlier file's
  // slower answer is dropped.
  const readFile = (file: File) =>
    read.mutate(file, {
      onSuccess: ({ json, preview }) =>
        setChosen({
          json,
          preview,
          // A connection whose name is already saved is left unticked: ticking it replaces the saved one.
          connections: preview.connections
            .map((c) => c.name)
            .filter((name) => !preview.conflicts.includes(name)),
          licenseKey: preview.license !== undefined && !licensed,
          settings: false,
          guarded: false,
          charts: preview.chartCount + preview.dashboardCount > 0,
          savedQueries: preview.savedQueryCount > 0,
          databaseLists: preview.databaseListCount > 0,
          snippets: preview.snippetCount > 0,
        }),
      onError: () => setChosen(undefined),
    });
  const run = useMutation({
    mutationFn: (c: Chosen) =>
      configClient.importConfig({
        json: c.json,
        connections: c.connections,
        licenseKey: c.licenseKey,
        settings: c.settings,
        guarded: c.guarded,
        charts: c.charts,
        savedQueries: c.savedQueries,
        databaseLists: c.databaseLists,
        snippets: c.snippets,
      }),
    onSuccess: async (_, c) => {
      notify(`Imported ${importing(c).join(", ")}`);
      setChosen(undefined);
      setRound((n) => n + 1);
      await Promise.all([
        refreshSettings(),
        c.licenseKey ? refetchLicense() : undefined,
        c.savedQueries ? refreshSavedQueries() : undefined,
        c.databaseLists ? refreshDatabaseLists() : undefined,
        c.snippets ? refreshSnippets() : undefined,
      ]);
      onImported();
    },
  });
  const nothing =
    !chosen ||
    (chosen.connections.length === 0 &&
      !chosen.licenseKey &&
      !chosen.settings &&
      !chosen.guarded &&
      !chosen.charts &&
      !chosen.savedQueries &&
      !chosen.snippets &&
      !chosen.databaseLists);
  const replaced = chosen
    ? chosen.connections.filter((name) => chosen.preview.conflicts.includes(name)).length
    : 0;

  return (
    <section
      className="settings-section"
      aria-labelledby="import-title"
      data-busy={read.isPending || run.isPending}
    >
      <SectionHead id="import-title" title="Import" />
      <div className="section-body">
        <p className="text-quiet form-note">
          Read a file dbSelect exported, or any dbSelect config file, and save what you tick. A
          connection that runs a command for a password or a passphrase shows the command: dbSelect
          runs it on this machine each time it opens the connection, so untick one whose command you
          do not know. Connections of Azure Data Studio, DBeaver, DataGrip, or TablePlus are{" "}
          <Link to="/connect/import" viewTransition>
            imported from the Connect screen
          </Link>
          .
        </p>
        <wa-file-input
          key={round}
          label="File to import"
          accept=".json,application/json"
          onInput={(e) => {
            const file = (e.target as WaFileInput).files[0];
            if (file === last.current) {
              return;
            }
            last.current = file;
            run.reset();
            if (file) {
              readFile(file);
            } else {
              read.reset();
              setChosen(undefined);
            }
          }}
        ></wa-file-input>
        {read.isPending && <Busy>Reading the file…</Busy>}
        {read.error && <ErrorCallout title="The file was not read" error={read.error} />}

        {chosen && (
          <fieldset className="pick-list enter">
            <legend>In the file</legend>
            {chosen.preview.connections.map((c) => (
              <wa-checkbox
                key={c.name}
                checked={chosen.connections.includes(c.name)}
                onInput={(e) =>
                  setChosen({
                    ...chosen,
                    connections: checked(e)
                      ? [...chosen.connections, c.name]
                      : chosen.connections.filter((n) => n !== c.name),
                  })
                }
              >
                <Pick connection={c}>
                  {" "}
                  {chosen.preview.conflicts.includes(c.name) && (
                    <span className="chip chip-warning">replaces the saved one</span>
                  )}
                </Pick>
                {(commandsOf(c).length > 0 || c.mcpAccess !== McpAccess.UNSPECIFIED) && (
                  <span slot="hint" className="pick-command">
                    {c.mcpAccess !== McpAccess.UNSPECIFIED && (
                      <span>AI clients may use it: {accessText[c.mcpAccess].toLowerCase()}</span>
                    )}
                    {commandsOf(c).map(([what, command]) => (
                      <span key={what}>
                        Runs at each connect, {what}: <code>{joinCommand(command)}</code>
                      </span>
                    ))}
                  </span>
                )}
              </wa-checkbox>
            ))}
            {chosen.preview.chartCount + chosen.preview.dashboardCount > 0 && (
              <wa-checkbox
                checked={chosen.charts}
                onInput={(e) => setChosen({ ...chosen, charts: checked(e) })}
              >
                {chartsText(chosen.preview.chartCount, chosen.preview.dashboardCount)}{" "}
                <span className="text-quiet pick-detail">
                  each on a connection that is saved once this is imported
                </span>
              </wa-checkbox>
            )}
            {chosen.preview.savedQueryCount > 0 && (
              <wa-checkbox
                checked={chosen.savedQueries}
                onInput={(e) => setChosen({ ...chosen, savedQueries: checked(e) })}
              >
                Its {countOf(chosen.preview.savedQueryCount, "saved query", "saved queries")}{" "}
                <span className="text-quiet pick-detail">
                  each on a connection that is saved once this is imported, or on every connection
                </span>
              </wa-checkbox>
            )}
            {chosen.preview.databaseListCount > 0 && (
              <wa-checkbox
                checked={chosen.databaseLists}
                onInput={(e) => setChosen({ ...chosen, databaseLists: checked(e) })}
              >
                Its {countOf(chosen.preview.databaseListCount, "database list")}{" "}
                <span className="text-quiet pick-detail">
                  each with the databases whose connection is saved once this is imported
                </span>
              </wa-checkbox>
            )}
            {chosen.preview.snippetCount > 0 && (
              <wa-checkbox
                checked={chosen.snippets}
                onInput={(e) => setChosen({ ...chosen, snippets: checked(e) })}
              >
                Its {countOf(chosen.preview.snippetCount, "snippet")}{" "}
                <span className="text-quiet pick-detail">
                  each in place of one of yours that has its letters
                </span>
              </wa-checkbox>
            )}
            {chosen.preview.license && (
              <wa-checkbox
                checked={chosen.licenseKey}
                onInput={(e) => setChosen({ ...chosen, licenseKey: checked(e) })}
              >
                The license of {chosen.preview.license.licensee}{" "}
                <span className="text-quiet pick-detail">
                  {licenseSummary(chosen.preview.license)}
                </span>
              </wa-checkbox>
            )}
            {chosen.preview.settings && (
              <wa-checkbox
                checked={chosen.settings}
                onInput={(e) => setChosen({ ...chosen, settings: checked(e) })}
              >
                Its settings, over this dbSelect's
              </wa-checkbox>
            )}
            {chosen.preview.guarded && (
              <wa-checkbox
                checked={chosen.guarded}
                onInput={(e) => setChosen({ ...chosen, guarded: checked(e) })}
              >
                Its settings for programs, AI clients, and questions
                <span slot="hint" className="pick-command">
                  {guardedText(chosen.preview.guarded).map(([what, value]) => (
                    <span key={what}>
                      {what}
                      {value !== "" && (
                        <>
                          : <code>{value}</code>
                        </>
                      )}
                    </span>
                  ))}
                </span>
              </wa-checkbox>
            )}
            {chosen.preview.connections.length === 0 &&
              chosen.preview.chartCount + chosen.preview.dashboardCount === 0 &&
              chosen.preview.savedQueryCount === 0 &&
              chosen.preview.databaseListCount === 0 &&
              chosen.preview.snippetCount === 0 &&
              !chosen.preview.license &&
              !chosen.preview.guarded &&
              !chosen.preview.settings && <p className="report-none">The file holds nothing.</p>}
          </fieldset>
        )}
        {run.error && <ErrorCallout title="Nothing was imported" error={run.error} />}
        <div className="form-actions">
          <wa-button
            variant={nothing ? "neutral" : "brand"}
            appearance={nothing ? "outlined" : "accent"}
            disabled={nothing}
            loading={run.isPending}
            onClick={() => chosen && !run.isPending && run.mutate(chosen)}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faFileImport} />
            </span>
            Import
          </wa-button>
          <span className="text-quiet form-note">
            {!chosen
              ? "Choose a file to see what it holds."
              : nothing
                ? "Nothing is ticked."
                : `Saves ${listOf(importing(chosen))}${
                    replaced > 0
                      ? `, replacing ${countOf(replaced, "saved connection")} of the same name`
                      : ""
                  }.`}
          </span>
        </div>
      </div>
    </section>
  );
}

/** chartsText names what a file holds of charts and dashboards: "Its 3 charts and 1 dashboard". */
function chartsText(charts: number, dashboards: number): string {
  const parts = [
    ...(charts > 0 ? [countOf(charts, "chart")] : []),
    ...(dashboards > 0 ? [countOf(dashboards, "dashboard")] : []),
  ];
  return `Its ${listOf(parts)}`;
}

/** guardedText says each setting of a file's that runs a program, lets an AI client in, or stops a question. */
function guardedText(g: GuardedSettings): [string, string][] {
  const says: [string, string][] = Object.entries(g.toolPaths).map(([tool, path]) => [
    `Runs as ${tool}, for a dump or a restore`,
    path,
  ]);
  const { mcpEnabled, mcpAuth, mcpListenAddr, mcpDumpFolder, confirmNoWhere } =
    GuardedSettingsSchema.field;
  if (isFieldSet(g, mcpEnabled)) {
    says.push([g.mcpEnabled ? "Turns the MCP server on" : "Turns the MCP server off", ""]);
  }
  if (isFieldSet(g, mcpAuth)) {
    says.push([
      g.mcpAuth
        ? "Requires the MCP server's token"
        : "Requires no token: every program on this machine can call the MCP server",
      "",
    ]);
  }
  if (isFieldSet(g, mcpListenAddr)) {
    says.push(["Serves AI clients at", g.mcpListenAddr]);
  }
  if (isFieldSet(g, mcpDumpFolder)) {
    says.push([
      g.mcpDumpFolder === ""
        ? "Lets AI clients write no dump"
        : "Lets AI clients write dumps under",
      g.mcpDumpFolder,
    ]);
  }
  if (isFieldSet(g, confirmNoWhere)) {
    says.push([
      g.confirmNoWhere
        ? "Asks before an UPDATE or DELETE with no WHERE"
        : "Stops asking before an UPDATE or DELETE with no WHERE",
      "",
    ]);
  }
  return says;
}

/** commandsOf is each command a connection runs at each connect, with the secret it prints. */
function commandsOf(c: SavedConnection): [string, string[]][] {
  const commands: [string, string[]][] = [
    ["for the password", c.passwordCommand],
    ["for the AI login's password", c.mcpLogin?.passwordCommand ?? []],
    [
      "for the SSH key's passphrase",
      c.ssh?.signIn.case === "keyFile" ? c.ssh.signIn.value.passphraseCommand : [],
    ],
    [
      "for the SSH password",
      c.ssh?.signIn.case === "password" ? c.ssh.signIn.value.passwordCommand : [],
    ],
  ];
  return commands.filter(([, command]) => command.length > 0);
}
