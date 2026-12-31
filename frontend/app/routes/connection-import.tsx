import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import "@awesome.me/webawesome-pro/dist/components/file-input/file-input.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaFileInput from "@awesome.me/webawesome-pro/dist/components/file-input/file-input.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faArrowRotateRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRotateRight";
import { faFileImport } from "@fortawesome/sharp-solid-svg-icons/faFileImport";
import { faLock } from "@fortawesome/sharp-solid-svg-icons/faLock";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { keepPreviousData, useMutation, useQueries, useQuery } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { Screen } from "~/components/screen";
import { notify } from "~/components/toast";
import { describe } from "~/connect/saved-card";
import { behind, importable, ticked, toolName, tools } from "~/connect/tools";
import type { ToolConnection, ToolFile } from "~/gen/dbselect/v1/config_service_pb";
import { ExternalTool, PasswordStore } from "~/gen/dbselect/v1/connection_pb";
import { configClient } from "~/lib/api";
import { fetchSession } from "~/lib/session";
import { useSaveKey } from "~/lib/save-key";
import { refreshSettings } from "~/lib/settings";
import { countOf, listOf } from "~/lib/text";
import { Pick } from "~/settings/pick";

export async function clientLoader() {
  await fetchSession();
  return null;
}

/** Chosen is a file the customer picked. */
interface Chosen {
  id: number;
  name: string;
  content: Uint8Array<ArrayBuffer>;
}

/** Group is one file's connections on the screen, with a key that outlives its being read again. */
interface Group {
  key: string;
  file: ToolFile;
  chosen?: Chosen;
}

/** ConnectionImport brings in the connections other database tools saved: those it finds, and those of a file. */
export default function ConnectionImport() {
  const navigate = useNavigate();
  const [passwords, setPasswords] = useState(false);
  const [files, setFiles] = useState<Chosen[]>([]);
  // What was ticked or unticked by hand, by its group and its place there: reading a file again, with its passwords or
  // without them, changes a connection's id and keeps its place.
  const [picked, setPicked] = useState<Record<string, boolean>>({});

  const fresh = { gcTime: 0, staleTime: Number.POSITIVE_INFINITY, refetchOnWindowFocus: false };
  const look = useQuery({
    ...fresh,
    queryKey: ["tool-connections", passwords],
    queryFn: () => configClient.findToolConnections({ passwords }),
    placeholderData: keepPreviousData,
  });
  const reads = useQueries({
    queries: files.map((file) => ({
      ...fresh,
      queryKey: ["tool-file", file.id, passwords],
      queryFn: () => configClient.readToolConnections({ content: file.content, passwords }),
    })),
  });

  const found = look.data?.files ?? [];
  const here: Group[] = found.map((file) => ({ key: file.path, file }));
  const read: Group[] = files.flatMap((chosen, i) => {
    const file = reads[i]?.data?.file;
    return file ? [{ key: `file:${chosen.id}`, file, chosen }] : [];
  });
  const groups = [...here, ...read];
  const isTicked = (group: Group, at: number, c: ToolConnection) =>
    importable(c) && (picked[`${group.key}\n${at}`] ?? ticked(c));
  const taken = groups.flatMap((group) =>
    group.file.connections.filter((c, at) => isTicked(group, at, c)),
  );
  const tick = (group: Group, on: boolean, only?: number) =>
    setPicked((before) => ({
      ...before,
      ...Object.fromEntries(
        group.file.connections.flatMap((c, at) =>
          importable(c) && (only === undefined || only === at) ? [[`${group.key}\n${at}`, on]] : [],
        ),
      ),
    }));

  const run = useMutation({
    mutationFn: () =>
      configClient.importToolConnections({
        passwords,
        selections: groups.flatMap((group) => {
          const ids = group.file.connections
            .filter((c, at) => isTicked(group, at, c))
            .map((c) => c.id);
          return ids.length === 0
            ? []
            : [
                {
                  file: group.chosen
                    ? ({ case: "content", value: group.chosen.content } as const)
                    : ({ case: "path", value: group.file.path } as const),
                  ids,
                },
              ];
        }),
      }),
    onSuccess: async ({ connections, passwordCount, passwordStore }) => {
      const asks = connections.filter((c) => c.importedFrom !== ExternalTool.UNSPECIFIED).length;
      const where =
        passwordStore === PasswordStore.KEYRING ? "the system keyring" : "the config file";
      notify(
        [
          `Imported ${countOf(connections.length, "connection")}.`,
          ...(passwordCount > 0
            ? [`${countOf(passwordCount, "password")} saved in ${where}.`]
            : []),
          ...(asks > 0
            ? [
                asks === connections.length && asks > 1
                  ? "Each asks for its password the first time you connect."
                  : `${asks === 1 ? "One asks for its password" : `${asks} ask for their passwords`} the first time you connect.`,
              ]
            : []),
        ].join(" "),
      );
      await refreshSettings();
      await navigate("/connect", { viewTransition: true });
    },
  });
  const busy = run.isPending;
  // What is drawn while the files are read again is what they held before.
  const looking = look.isFetching || reads.some((r) => r.isFetching);
  const nothing = taken.length === 0 || looking;
  const start = () => !nothing && !busy && run.mutate();
  useSaveKey(start);

  // The file last read: the input's own event arrives once with the file before it, which is not read again.
  const last = useRef<File>(undefined);
  const [round, setRound] = useState(0);
  const choose = async (file: File) => {
    const content = new Uint8Array(await file.arrayBuffer());
    // A file that was not read gives way to the next.
    setFiles((before) => [
      ...before.filter((_, i) => !reads[i]?.error),
      { id: Date.now(), name: file.name, content },
    ]);
    last.current = undefined;
    setRound((n) => n + 1);
  };

  const count = found.reduce((n, f) => n + f.connections.length, 0);
  const holding = new Set(found.filter((f) => f.connections.length > 0).map((f) => f.tool)).size;
  const left = behind(groups.map((g) => g.file));
  const withPassword = taken.filter((c) => c.hasPassword).length;
  const failed = files.flatMap((file, i) =>
    reads[i]?.error ? [{ file, error: reads[i].error }] : [],
  );

  const draw = (group: Group) => (
    <ToolGroup
      key={group.key}
      group={group}
      passwords={passwords}
      disabled={busy}
      isTicked={(at, c) => isTicked(group, at, c)}
      onTick={(on, at) => tick(group, on, at)}
      onRemove={
        group.chosen && (() => setFiles((before) => before.filter((f) => f !== group.chosen)))
      }
    />
  );

  return (
    <Screen>
      <div className="page-head">
        <div className="page-head-text">
          <p className="eyebrow">From another tool</p>
          <h1>Import connections</h1>
        </div>
      </div>
      <p className="text-quiet form-note">
        dbSelect reads the connections that Azure Data Studio, DBeaver, DataGrip, and TablePlus
        saved on this computer, and saves the ones you tick. Their files are not changed, and
        nothing already saved in dbSelect is replaced.
      </p>
      <div className="import-passwords">
        <p className="form-note">
          <FontAwesomeIcon icon={faLock} />{" "}
          {passwords ? (
            <>
              <strong>Passwords in the tools' own files are read.</strong> Those are DBeaver's
              credentials file and what a connections file itself holds, never a system keyring.
              dbSelect asks for the rest the first time you connect.
            </>
          ) : (
            <>
              <strong>Passwords are not read.</strong> dbSelect asks for each one the first time you
              connect, and keeps it where you say.
            </>
          )}
        </p>
        <wa-switch
          checked={passwords}
          disabled={busy}
          onInput={(e) => setPasswords((e.target as WaSwitch).checked)}
        >
          Bring saved passwords
        </wa-switch>
      </div>

      <section aria-labelledby="import-here" className="import-section" data-busy={look.isFetching}>
        <div className="section-head">
          <h2 className="eyebrow" id="import-here">
            On this computer
          </h2>
          <div className="section-head-actions">
            <wa-button
              size="s"
              appearance="plain"
              disabled={busy}
              onClick={() => {
                setPicked({});
                void look.refetch();
              }}
            >
              <span slot="start">
                <FontAwesomeIcon icon={faArrowRotateRight} />
              </span>
              Look again
            </wa-button>
          </div>
        </div>
        {look.isFetching && <Busy>Looking for connections on this computer…</Busy>}
        {look.error && <ErrorCallout title="Nothing was looked for" error={look.error} />}
        {look.data && (
          <>
            <span className="wa-visually-hidden" role="status">
              {!look.isFetching &&
                `Found ${countOf(count, "connection")} in ${countOf(holding, "tool")}`}
            </span>
            {found.length === 0 ? (
              <>
                <EmptyState
                  icon={faMagnifyingGlass}
                  title="No connections found on this computer"
                  actions={
                    <wa-button
                      appearance="outlined"
                      onClick={() => void navigate("/connect/new", { viewTransition: true })}
                    >
                      New connection
                    </wa-button>
                  }
                >
                  dbSelect looked where Azure Data Studio, DBeaver, DataGrip, and TablePlus keep
                  them. Choose a file below, or add a connection by hand.
                </EmptyState>
                <wa-details appearance="plain" summary="Where it looked">
                  {look.data.places.map((place) => (
                    <p key={place.tool} className="form-note">
                      {toolName[place.tool]}
                      {place.paths.length === 0 && ": no usual place is known on this system"}
                      {place.paths.map((path) => (
                        <span key={path} className="mono text-quiet import-path">
                          {path}
                        </span>
                      ))}
                    </p>
                  ))}
                </wa-details>
              </>
            ) : (
              tools.map((tool) => {
                const own = here.filter((g) => g.file.tool === tool);
                return own.length > 0 ? (
                  own.map(draw)
                ) : (
                  <p key={tool} className="form-note import-none">
                    <strong>{toolName[tool]}</strong>{" "}
                    <span className="text-quiet">not found in its usual place</span>
                  </p>
                );
              })
            )}
          </>
        )}
      </section>

      <section aria-labelledby="import-file" className="import-section">
        <div className="section-head">
          <h2 className="eyebrow" id="import-file">
            From a file
          </h2>
        </div>
        <wa-file-input
          key={round}
          label="File to import"
          disabled={busy}
          onInput={(e) => {
            const file = (e.target as WaFileInput).files[0];
            if (file === last.current) {
              return;
            }
            last.current = file;
            if (file) {
              void choose(file);
            }
          }}
        >
          <span slot="hint">
            A connections file of any of the four tools, from this computer or another. dbSelect
            works out whose it is.
          </span>
        </wa-file-input>
        {reads.some((r) => r.isFetching) && <Busy>Reading the file…</Busy>}
        {failed.map(({ file, error }) => (
          <ErrorCallout key={file.id} title="The file was not read" error={error} />
        ))}
        {read.map(draw)}
      </section>

      {left.count > 0 && (
        <p className="form-note">
          {countOf(left.count, "connection")} {left.count === 1 ? "stays" : "stay"} behind: dbSelect
          does not connect to {listOf(left.databases)}.
        </p>
      )}
      {run.error && <ErrorCallout title="Nothing was imported" error={run.error} />}
      <div className="form-bar">
        <div className="form-actions">
          <wa-button
            variant={nothing ? "neutral" : "brand"}
            appearance={nothing ? "outlined" : "accent"}
            disabled={nothing}
            loading={busy}
            onClick={start}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faFileImport} />
            </span>
            Import
          </wa-button>
          <wa-button
            appearance="plain"
            disabled={busy}
            onClick={() => void navigate("/connect", { viewTransition: true })}
          >
            Cancel
          </wa-button>
        </div>
        <span className="text-quiet form-note">
          {nothing
            ? "Nothing is ticked."
            : `Saves ${countOf(taken.length, "connection")}, ${
                withPassword === 0
                  ? `${taken.length === 1 ? "" : "each "}without its password`
                  : withPassword === taken.length
                    ? `${taken.length === 1 ? "with its password" : "each with its password"}`
                    : `${withPassword} with ${withPassword === 1 ? "its password" : "their passwords"}`
              }.`}
        </span>
      </div>
    </Screen>
  );
}

/** ToolGroup is one file of a tool's, a tick for each of its connections. */
function ToolGroup({
  group: { key, file, chosen },
  passwords,
  disabled,
  isTicked,
  onTick,
  onRemove,
}: {
  group: Group;
  passwords: boolean;
  disabled: boolean;
  isTicked: (at: number, c: ToolConnection) => boolean;
  /** onTick ticks the connection at a place, or every one. */
  onTick: (on: boolean, at?: number) => void;
  onRemove?: () => void;
}) {
  const name = toolName[file.tool];
  if (file.error !== "") {
    return (
      <div className="import-unread">
        <ErrorCallout title={`${name}'s file was not read`} error={new Error(file.error)} />
        <span className="mono text-quiet import-path">{file.displayPath}</span>
      </div>
    );
  }
  const can = file.connections.filter(importable).length;
  const on = file.connections.filter((c, at) => isTicked(at, c)).length;
  const remove = onRemove && (
    <wa-button size="s" appearance="plain" disabled={disabled} onClick={onRemove}>
      Remove
    </wa-button>
  );
  if (file.connections.length === 0) {
    return (
      <p className="form-note import-none">
        <strong>{name}</strong>{" "}
        <span className="text-quiet">
          no connection in its file{" "}
          <span className="mono import-path">{chosen?.name ?? file.displayPath}</span>
        </span>
        {remove}
      </p>
    );
  }
  return (
    <fieldset className="pick-list enter">
      <legend>
        {chosen ? `${name} · ${chosen.name}` : name}{" "}
        <span className="chip">
          {on} of {can}
        </span>
      </legend>
      {!chosen && <span className="mono text-quiet import-path">{file.displayPath}</span>}
      {file.passwordNote !== "" && <p className="form-note">{file.passwordNote}</p>}
      {(can > 1 || remove) && (
        <div className="pick-all">
          {can > 1 && (
            <>
              <wa-button
                size="s"
                appearance="plain"
                disabled={disabled || on === can}
                onClick={() => onTick(true)}
              >
                Tick all
              </wa-button>
              <wa-button
                size="s"
                appearance="plain"
                disabled={disabled || on === 0}
                onClick={() => onTick(false)}
              >
                Untick all
              </wa-button>
            </>
          )}
          {remove}
        </div>
      )}
      {file.connections.map((c, at) => (
        <ToolPick
          key={`${key}\n${c.id}`}
          connection={c}
          tool={name}
          passwords={passwords}
          checked={isTicked(at, c)}
          disabled={disabled}
          onTick={(ticked) => onTick(ticked, at)}
        />
      ))}
    </fieldset>
  );
}

function ToolPick({
  connection: c,
  tool,
  passwords,
  checked,
  disabled,
  onTick,
}: {
  connection: ToolConnection;
  tool: string;
  passwords: boolean;
  checked: boolean;
  disabled: boolean;
  onTick: (ticked: boolean) => void;
}) {
  const entry = c.connection;
  if (!entry) {
    return null;
  }
  const saved = c.savedAs !== "";
  const renamed = c.saveName !== entry.name;
  const ssh = c.problem === "" ? entry.ssh : undefined;
  const secret = ssh?.signIn.case === "keyFile" ? "The key's passphrase" : "Its SSH password";
  const hints = [
    ...(c.problem === "" ? [] : [c.problem]),
    ...(c.leftOut.length === 0
      ? []
      : [
          <>
            Left out: <code>{c.leftOut.join(", ")}</code>
          </>,
        ]),
    ...c.notes,
    ...(ssh
      ? [
          `Brings its SSH tunnel to ${ssh.host}.${
            ssh.signIn.case !== undefined && !c.hasPassword ? ` ${secret} is asked for too.` : ""
          }`,
        ]
      : []),
    ...(passwords && c.problem === "" && !c.hasPassword && entry.importedFrom !== 0
      ? ["No password could be read for it, so dbSelect asks at the first connect."]
      : []),
    ...(saved && renamed ? [`Ticking it saves a second, as ${c.saveName}.`] : []),
  ];
  return (
    <wa-checkbox
      checked={checked}
      disabled={disabled || c.problem !== ""}
      onInput={(e) => onTick((e.target as WaCheckbox).checked)}
    >
      <Pick connection={entry} database={c.database || undefined}>
        {c.folder !== "" && <span className="text-quiet pick-detail">in {c.folder}</span>}
        {c.problem === "" && <span className="mono text-quiet pick-detail">{describe(entry)}</span>}
        {c.problem !== "" && (
          <span className="chip">{c.database !== "" ? "not supported" : "can't be read"}</span>
        )}
        {c.leftOut.length > 0 && c.problem === "" && (
          <span className="chip chip-warning">{countOf(c.leftOut.length, "option")} left out</span>
        )}
        {c.hasPassword && <span className="chip">with its password</span>}
        {saved ? (
          c.savedAs === entry.name ? (
            <span className="chip chip-quiet">already saved</span>
          ) : (
            <span className="chip chip-quiet chip-name">already saved as {c.savedAs}</span>
          )
        ) : (
          renamed &&
          c.problem === "" && (
            <span className="chip chip-quiet chip-name">saved as {c.saveName}</span>
          )
        )}
        {c.alsoIn !== ExternalTool.UNSPECIFIED && (
          <span className="chip chip-quiet">also in {toolName[c.alsoIn]}</span>
        )}
      </Pick>
      {hints.length > 0 && (
        <span slot="hint" className="pick-command">
          {hints.map((hint, i) => (
            // oxlint-disable-next-line react/no-array-index-key
            <span key={i}>{hint}</span>
          ))}
        </span>
      )}
      <span className="wa-visually-hidden">from {tool}</span>
    </wa-checkbox>
  );
}
