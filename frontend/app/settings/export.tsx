import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faFileExport } from "@fortawesome/sharp-solid-svg-icons/faFileExport";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import type { SavedConnection } from "~/gen/dbselect/v1/connection_pb";
import { configClient } from "~/lib/api";
import { downloadFile } from "~/lib/download";
import { useLicense } from "~/lib/license";
import { savedQueriesQuery } from "~/lib/saved-queries";
import { snippetsQuery } from "~/lib/snippets";
import { countOf, listOf } from "~/lib/text";
import { Pick } from "./pick";
import { SectionHead, SettingRow } from "./row";

const EXPORT_FILE = "dbselect-config.json";

const checked = (event: Event) => (event.target as WaSwitch | WaCheckbox).checked;

/** ExportConfig writes the chosen parts of the config file to a file the browser saves. */
export function ExportConfig({ saved }: { saved: SavedConnection[] }) {
  const licensed = useLicense().data?.license !== undefined;
  const [chosen, setChosen] = useState(() => saved.map((c) => c.name));
  const [secrets, setSecrets] = useState(false);
  const [licenseKey, setLicenseKey] = useState(false);
  const [settings, setSettings] = useState(false);
  const [charts, setCharts] = useState(true);
  const [savedQueries, setSavedQueries] = useState(true);
  const [databaseLists, setDatabaseLists] = useState(true);
  const [snippets, setSnippets] = useState(true);
  const written = useQuery(snippetsQuery).data?.snippets.length ?? 0;
  const everyConnection =
    useQuery(savedQueriesQuery).data?.savedQueries.filter((q) => q.connection === "").length ?? 0;

  const run = useMutation({
    mutationFn: () =>
      configClient.exportConfig({
        connections: chosen,
        secrets,
        licenseKey,
        settings,
        charts,
        savedQueries,
        databaseLists,
        snippets,
      }),
    onSuccess: ({ json }) => {
      downloadFile(EXPORT_FILE, "application/json", json);
      notify(`Exported to ${EXPORT_FILE}`);
    },
  });
  const nothing =
    chosen.length === 0 &&
    !licenseKey &&
    !settings &&
    !(savedQueries && everyConnection > 0) &&
    !(snippets && written > 0);
  const their = chosen.length === 1 ? "its" : "their";
  const holds = [
    ...(chosen.length > 0
      ? [
          `${countOf(chosen.length, "connection")} ${secrets ? `with ${their} passwords` : "without passwords"}`,
        ]
      : []),
    ...(charts && chosen.length > 0 ? [`${their} charts and dashboards`] : []),
    ...(savedQueries ? ["the saved queries"] : []),
    ...(databaseLists && chosen.length > 0
      ? [`the database lists ${chosen.length === 1 ? "it is" : "they are"} in`]
      : []),
    ...(snippets && written > 0 ? ["your snippets"] : []),
    ...(licenseKey && licensed ? ["the license key"] : []),
    ...(settings ? ["every setting"] : []),
  ];

  return (
    <section className="settings-section" aria-labelledby="export-title" data-busy={run.isPending}>
      <SectionHead id="export-title" title="Export" />
      <div className="section-body">
        <p className="text-quiet form-note">
          A file another dbSelect imports, or runs on as its config file. Choose what goes in it.
        </p>

        {saved.length > 0 ? (
          <fieldset className="pick-list">
            <legend>
              Connections
              <span className="chip">
                {chosen.length} of {saved.length}
              </span>
            </legend>
            {saved.length > 1 && (
              <div className="pick-all">
                <wa-button
                  size="s"
                  appearance="plain"
                  disabled={chosen.length === saved.length}
                  onClick={() => setChosen(saved.map((c) => c.name))}
                >
                  Tick all
                </wa-button>
                <wa-button
                  size="s"
                  appearance="plain"
                  disabled={chosen.length === 0}
                  onClick={() => setChosen([])}
                >
                  Tick none
                </wa-button>
              </div>
            )}
            {saved.map((c) => (
              <wa-checkbox
                key={c.name}
                checked={chosen.includes(c.name)}
                onInput={(e) =>
                  setChosen(
                    checked(e)
                      ? saved.map((s) => s.name).filter((n) => n === c.name || chosen.includes(n))
                      : chosen.filter((n) => n !== c.name),
                  )
                }
              >
                <Pick connection={c} />
              </wa-checkbox>
            ))}
          </fieldset>
        ) : (
          <p className="report-none">No connection is saved.</p>
        )}

        <div className="setting-list">
          <SettingRow
            control="switch"
            name="Include charts and dashboards"
            hint="The saved charts and dashboards of the connections ticked, each chart with its statement."
          >
            <wa-switch
              checked={charts && chosen.length > 0}
              disabled={chosen.length === 0}
              onInput={(e) => setCharts(checked(e))}
            >
              <span className="wa-visually-hidden">Include charts and dashboards</span>
            </wa-switch>
          </SettingRow>
          <SettingRow
            control="switch"
            name="Include saved queries"
            hint="The saved queries of the connections ticked, and those offered on every connection."
          >
            <wa-switch checked={savedQueries} onInput={(e) => setSavedQueries(checked(e))}>
              <span className="wa-visually-hidden">Include saved queries</span>
            </wa-switch>
          </SettingRow>
          <SettingRow
            control="switch"
            name="Include database lists"
            hint="The lists of databases a query runs on, each with those of the connections ticked alone."
          >
            <wa-switch
              checked={databaseLists && chosen.length > 0}
              disabled={chosen.length === 0}
              onInput={(e) => setDatabaseLists(checked(e))}
            >
              <span className="wa-visually-hidden">Include database lists</span>
            </wa-switch>
          </SettingRow>
          <SettingRow
            control="switch"
            name="Include snippets"
            hint={
              written > 0
                ? "The snippets you wrote for the SQL editor. Which built-in ones are off is a setting."
                : "You have written none."
            }
          >
            <wa-switch
              checked={snippets && written > 0}
              disabled={written === 0}
              onInput={(e) => setSnippets(checked(e))}
            >
              <span className="wa-visually-hidden">Include snippets</span>
            </wa-switch>
          </SettingRow>
          <SettingRow
            control="switch"
            name="Include passwords"
            hint="Connection passwords, the passwords in connection URLs, AI logins' passwords, SSH key passphrases, and SSH passwords. Without this the file holds none of them."
            marks={secrets && <span className="chip chip-warning pop">plain text</span>}
          >
            <wa-switch checked={secrets} onInput={(e) => setSecrets(checked(e))}>
              <span className="wa-visually-hidden">Include passwords</span>
            </wa-switch>
          </SettingRow>
          <SettingRow
            control="switch"
            name="Include the license key"
            hint={
              licensed ? "The importing dbSelect is licensed by it." : "This dbSelect has none."
            }
          >
            <wa-switch
              checked={licenseKey && licensed}
              disabled={!licensed}
              onInput={(e) => setLicenseKey(checked(e))}
            >
              <span className="wa-visually-hidden">Include the license key</span>
            </wa-switch>
          </SettingRow>
          <SettingRow
            control="switch"
            name="Include settings"
            hint="Every setting on these pages, as it stands now."
          >
            <wa-switch checked={settings} onInput={(e) => setSettings(checked(e))}>
              <span className="wa-visually-hidden">Include settings</span>
            </wa-switch>
          </SettingRow>
        </div>

        {secrets && (
          <wa-callout variant="warning" className="enter">
            <span slot="icon">
              <FontAwesomeIcon icon={faTriangleExclamation} />
            </span>
            The file will hold passwords in plain text. Whoever has it can read them.
          </wa-callout>
        )}
        {run.error && (
          <ErrorCallout
            title="Nothing was exported"
            error={run.error}
            onRetry={() => run.mutate()}
          />
        )}
        <div className="form-actions">
          <wa-button
            variant="brand"
            disabled={nothing}
            loading={run.isPending}
            onClick={() => !run.isPending && run.mutate()}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faFileExport} />
            </span>
            Export
          </wa-button>
          <span className="text-quiet form-note">
            {nothing ? (
              "Nothing is chosen."
            ) : (
              <>
                <span className="mono">{EXPORT_FILE}</span> will hold {listOf(holds)}.
              </>
            )}
          </span>
        </div>
      </div>
    </section>
  );
}
