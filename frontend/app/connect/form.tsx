import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import "@awesome.me/webawesome-pro/dist/components/radio/radio.js";
import type WaRadioGroup from "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import { faArrowLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowLeft";
import { faFolderOpen } from "@fortawesome/sharp-solid-svg-icons/faFolderOpen";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { Link, useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { Screen } from "~/components/screen";
import { TabPanel, Tabs } from "~/components/tabs";
import { notify } from "~/components/toast";
import { DUMP_LETTERS } from "~/files/letters";
import { openFiles, sayUnopened } from "~/files/open";
import { connect } from "~/files/unlock";
import {
  Engine,
  McpAccess,
  PasswordStore,
  type EngineTraits,
} from "~/gen/dbselect/v1/connection_pb";
import { configClient } from "~/lib/api";
import { findDump } from "~/dump/open";
import { engineMark, engineText } from "~/lib/engine";
import { typed } from "~/lib/events";
import { useMedia } from "~/lib/media";
import { accessAllowed, accessText, accessLevels, aiReadOnly, asksToRead } from "~/lib/mcp";
import { useOpened } from "~/lib/session";
import {
  choiceOf,
  choices,
  commanded,
  fileKept,
  guarded,
  keepsPassword,
  sshCommanded,
  traitsOf,
  unplaced,
  withEngine,
  withTarget,
  type Draft,
} from "./draft";
import { AccessFields } from "./access-fields";
import { connectOf, pathsOf, savedOf } from "./entry";
import {
  BesideApp,
  DumpField,
  FileField,
  FilePlace,
  FilesField,
  ServerFields,
  UrlField,
} from "./fields";
import { MoreOptions } from "./more-options";

/** What the form's three buttons do: save and open, save, or open without saving. */
type Action = "saveAndConnect" | "save" | "once";

/** Failed names the step that failed, so a connection that was saved but did not open says so. */
class Failed extends Error {
  constructor(
    readonly title: string,
    readonly reason: unknown,
  ) {
    super(title);
  }
}

async function step<T>(title: string, call: () => Promise<T>): Promise<T> {
  try {
    return await call();
  } catch (reason) {
    throw new Failed(title, reason);
  }
}

/** checkDump refuses a path given as a dump's or a backup's that holds none. */
async function checkDump(draft: Draft) {
  if (draft.dump) {
    await Promise.all(pathsOf(draft.files).map(findDump));
  }
}

export function ConnectionForm({
  engines,
  initial,
  keyring,
  secretError,
  editing: initialEditing,
  hasSaved,
  open,
}: {
  engines: EngineTraits[];
  initial: Draft;
  /** keyring is whether the app's machine has a keyring a password can go to, and why not. */
  keyring: { available: boolean; error: string };
  /** secretError is why the keyring did not give the password of the connection the form was filled from. */
  secretError: string;
  /** editing is the saved connection the form replaces; without it the form makes a new one. */
  editing?: string;
  hasSaved: boolean;
  open: number;
}) {
  const navigate = useNavigate();
  const opened = useOpened();
  const narrow = useMedia("(width < 34rem)");
  const [draft, setDraft] = useState(initial);
  const [editing, setEditing] = useState(initialEditing);
  const set = (patch: Partial<Draft>) =>
    setDraft((d) => withTarget(d, { ...d, ...patch }, engines));
  const traits = traitsOf(engines, draft.engine);
  const readsFiles = choices(engines).find((t) => t.files);
  const enforced = aiReadOnly(engines, draft.engine);
  const guard = guarded(draft, engines);
  const named = draft.name.trim() !== "";
  const showUrl = !traits?.file || draft.source === "url";
  const keeps = keepsPassword(draft, engines);
  const inKeyring = keeps && draft.passwordStore === PasswordStore.KEYRING;
  // A command is a saved connection's: Connect once has no entry to run one for.
  const byCommand = commanded(draft, engines);
  const sshByCommand = sshCommanded(draft);
  const once = !byCommand && !sshByCommand;
  const serverless = unplaced(draft, engines);

  const run = useMutation({
    mutationFn: async (action: Action) => {
      if (action === "once") {
        return step("Connection failed", async () => {
          await checkDump(draft);
          return connect(connectOf(draft, engines));
        });
      }
      // Before it is saved, since a file that is no dump would open as another kind of connection.
      if (action !== "save") {
        await step("Nothing was saved or opened", () => checkDump(draft));
      }
      const connection = savedOf(draft, engines);
      const saved = await step("The connection was not saved", async () =>
        editing === undefined
          ? (await configClient.createSavedConnection({ connection })).connection
          : (await configClient.updateSavedConnection({ name: editing, connection })).connection,
      );
      const name = saved?.name ?? connection.name ?? "";
      setEditing(name);
      if (action === "save") {
        return undefined;
      }
      return step("Saved, but the connection failed", () =>
        connect({ source: { case: "savedName", value: name }, readOnly: draft.readOnly }),
      );
    },
    onSuccess: async (response) => {
      if (response) {
        await opened(response.connection);
        sayUnopened(response.unopenedFiles);
        return;
      }
      notify(`Saved ${draft.name.trim()}`);
      await navigate("/connect", { viewTransition: true });
    },
  });
  const act = (action: Action) => {
    if (!run.isPending && !serverless && (action !== "once" || once)) {
      run.mutate(action);
    }
  };
  const failed = run.error instanceof Failed ? run.error : undefined;
  // The bar over the form's foot would hide what is only brought to the edge.
  const failure = useRef<HTMLDivElement>(null);
  useEffect(() => {
    failure.current?.scrollIntoView({ block: "center" });
  }, [failed]);

  return (
    <Screen
      bar={
        (hasSaved || open > 0) && (
          <Link to={hasSaved ? "/connect" : "/"} className="appbar-back" viewTransition>
            <FontAwesomeIcon icon={faArrowLeft} />{" "}
            {hasSaved ? "Saved connections" : "Back to the open connections"}
          </Link>
        )
      }
    >
      <div className="page-head">
        <div className="page-head-text">
          <p className="eyebrow">{editing === undefined ? "A saved connection" : editing}</p>
          <h1>{editing === undefined ? "New connection" : "Edit connection"}</h1>
          <p className="text-quiet">
            Save it to connect again with one click, or connect once and save nothing.
          </p>
          {editing === undefined && (
            <p className="text-quiet">
              Coming from another tool?{" "}
              <Link to="/connect/import" viewTransition>
                Import its connections.
              </Link>
            </p>
          )}
        </div>
        {editing === undefined && (
          <div className="page-head-actions">
            <wa-button appearance="outlined" onClick={openFiles}>
              <span slot="start">
                <FontAwesomeIcon icon={faFolderOpen} />
              </span>
              Open files
            </wa-button>
          </div>
        )}
      </div>

      {secretError !== "" && (
        <wa-callout variant="warning">
          <span slot="icon">
            <FontAwesomeIcon icon={faTriangleExclamation} />
          </span>
          <strong>The password was not read from the system keyring</strong>
          <div className="mono" style={{ marginBlockStart: "var(--wa-space-2xs)" }}>
            {secretError}
          </div>
          <div style={{ marginBlockStart: "var(--wa-space-2xs)" }}>
            Saved without entering it again, the connection has no password.
          </div>
        </wa-callout>
      )}

      <form
        className="connection-form"
        data-busy={run.isPending}
        onSubmit={(event) => {
          event.preventDefault();
          act(named ? "saveAndConnect" : "once");
        }}
      >
        <fieldset className="form-section engine-picker">
          <legend className="eyebrow">Database</legend>
          <div className="engine-tiles" role="radiogroup" aria-label="Engine">
            {choices(engines).map((t) => (
              <label key={t.engine} className="engine-tile">
                <input
                  type="radio"
                  name="engine"
                  className="wa-visually-hidden"
                  checked={choiceOf(engines, draft.engine) === t.engine && !draft.dump}
                  onChange={() => setDraft((d) => withEngine(d, t.engine, engines))}
                />
                <span className="engine-mark" aria-hidden="true">
                  {engineMark(t.engine)}
                </span>
                <span className="engine-tile-name">{engineText(t.engine).choice}</span>
              </label>
            ))}
            {readsFiles && (
              <label className="engine-tile">
                <input
                  type="radio"
                  name="engine"
                  className="wa-visually-hidden"
                  checked={draft.dump}
                  onChange={() =>
                    setDraft((d) => ({ ...withEngine(d, readsFiles.engine, engines), dump: true }))
                  }
                />
                <span className="engine-mark" aria-hidden="true">
                  {DUMP_LETTERS}
                </span>
                <span className="engine-tile-name">Dump or backup</span>
              </label>
            )}
          </div>
        </fieldset>

        <section className="form-section">
          <h2 className="eyebrow">Connection</h2>
          <wa-input
            label="Name"
            placeholder="prod-readonly"
            value={draft.name}
            onInput={(e) => set({ name: typed(e) })}
          >
            <span slot="hint">What the connection is saved as. Connect once needs none.</span>
          </wa-input>

          {traits?.file && !traits.files && !traits.filePassword && (
            <FilePlace draft={draft} set={set} keyring={keyring.available} />
          )}

          {showUrl && (
            <Tabs
              label="How the connection is given"
              base="source"
              className="source-tabs"
              active={draft.source}
              onChange={(source) => set({ source })}
              tabs={[
                { name: "fields", label: traits?.file ? "File" : "Fields" },
                { name: "url", label: "URL" },
              ]}
            />
          )}
          {showUrl ? (
            <TabPanel base="source" name="fields" active={draft.source === "fields"}>
              {traits?.file ? (
                <FileField draft={draft} set={set} />
              ) : (
                <ServerFields draft={draft} set={set} traits={traits} password={!byCommand} />
              )}
            </TabPanel>
          ) : draft.dump ? (
            <DumpField draft={draft} set={set} password={!byCommand} />
          ) : traits?.files ? (
            <FilesField draft={draft} set={set} />
          ) : traits?.filePassword ? (
            <AccessFields draft={draft} set={set} password={!byCommand} />
          ) : (
            <FileField draft={draft} set={set} />
          )}
          {showUrl && (
            <TabPanel base="source" name="url" active={draft.source === "url"}>
              <UrlField draft={draft} set={set} password={!byCommand} />
            </TabPanel>
          )}
          {traits?.file && !traits.files && draft.ssh && <BesideApp />}
        </section>

        <section className="form-section">
          <h2 className="eyebrow">AI clients</h2>
          <wa-radio-group
            label="AI access"
            orientation={narrow ? "vertical" : "horizontal"}
            value={String(draft.mcpAccess)}
            onInput={(e) =>
              set({ mcpAccess: Number((e.target as WaRadioGroup).value) as McpAccess })
            }
          >
            {accessLevels.map((level) => (
              <wa-radio
                key={level}
                appearance="button"
                value={String(level)}
                disabled={
                  !accessAllowed(level, draft.readOnly || draft.engine === Engine.ACCESS, guard)
                }
              >
                {accessText[level]}
              </wa-radio>
            ))}
            <span slot="hint">
              What an AI client, such as Claude Code or Cursor, may do with the saved connection
              through dbSelect's MCP server. Off keeps it out of the client's sight. Approve each
              write shows you the exact SQL first, and runs it only when you say.
              {!enforced &&
                ` ${engineText(draft.engine).name} cannot enforce read-only for an AI client, so read-only is offered only with an AI login of its own that cannot write, under More options.`}
              {asksToRead(engines, draft.engine) &&
                ` Approve each write asks you for a read too, since ${engineText(draft.engine).name} can't refuse every write in one.`}
            </span>
          </wa-radio-group>
        </section>

        <MoreOptions
          draft={draft}
          set={set}
          setDraft={setDraft}
          engines={engines}
          keyring={keyring}
          byCommand={byCommand}
          inKeyring={inKeyring}
        />

        {failed && (
          <div ref={failure}>
            <ErrorCallout
              title={failed.title}
              error={failed.reason}
              onRetry={() => run.variables && act(run.variables)}
            />
          </div>
        )}

        <div className="form-bar">
          {run.isPending && run.variables !== "save" && traits?.file && draft.ssh && (
            <Busy>
              Opening {(draft.source === "url" ? draft.url : draft.file).split("/").at(-1)} on{" "}
              {draft.sshHost.trim()}…
            </Busy>
          )}
          <div className="form-actions">
            <wa-button
              type="submit"
              variant="brand"
              className="cta"
              disabled={!named || serverless}
              loading={run.isPending && run.variables === "saveAndConnect"}
            >
              Save &amp; connect
            </wa-button>
            <wa-button
              appearance="outlined"
              disabled={!named || serverless}
              loading={run.isPending && run.variables === "save"}
              onClick={() => act("save")}
            >
              Save
            </wa-button>
            <wa-button
              appearance="plain"
              disabled={!once || serverless}
              loading={run.isPending && run.variables === "once"}
              onClick={() => act("once")}
            >
              Connect once
            </wa-button>
          </div>
          {(serverless || !named) && (
            <p className="text-quiet form-note form-why">
              {serverless
                ? "Give the SSH server that holds the file."
                : "Name the connection to save it."}
            </p>
          )}
          <p className="text-quiet form-note form-fine">
            {byCommand
              ? "A saved connection is written to dbSelect's config file with its command, and no password. Connect once runs no command: save the connection to open it."
              : `${
                  traits?.file && (!keeps || draft.password === "")
                    ? fileKept(draft)
                    : inKeyring
                      ? "A saved connection is written to dbSelect's config file, and its password to this machine's keyring."
                      : "A saved connection is written to dbSelect's config file, its password in plain text."
                } ${
                  once
                    ? "Connect once keeps it in dbSelect's memory alone and writes it nowhere."
                    : `Its SSH ${sshByCommand === "password" ? "password" : "key's passphrase"} comes from a command, which Connect once does not run: save the connection to open it.`
                }`}
          </p>
        </div>
      </form>
    </Screen>
  );
}
