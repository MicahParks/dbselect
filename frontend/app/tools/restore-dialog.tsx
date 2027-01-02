import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faFileArrowUp } from "@fortawesome/sharp-solid-svg-icons/faFileArrowUp";
import { faLock } from "@fortawesome/sharp-solid-svg-icons/faLock";
import { faServer } from "@fortawesome/sharp-solid-svg-icons/faServer";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useCallback, useEffect, useState } from "react";

import type { DumpTraits } from "~/gen/dbselect/v1/connection_pb";
import { client } from "~/lib/api";
import { desktop } from "~/lib/desktop";
import { engineMark, engineName } from "~/lib/engine";
import { typed } from "~/lib/events";
import { invalidateCatalog, label } from "~/lib/session";
import { formatBytes } from "~/lib/text";
import { useConfirmedWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import { CLEAN, formatOf, nameOf, offered, startsOn } from "./model";
import {
  ExtraArguments,
  PartlyNote,
  PathField,
  Switches,
  ToolsNote,
  dumpDirectory,
  useTools,
} from "./parts";
import { running } from "./lifecycle";
import { closeToolDialog } from "./open";
import { useToolRun, type ToolRun } from "./run";
import { RunView } from "./run-view";
import { OpenDump, opensDump } from "./open-dump";
import { FormatField, RunFooter, ToolDialog } from "./tool-dialog";

const close = () => closeToolDialog("restore");

/**
 * RestoreDialog reads a dump into the connection's database with the database's own tool. It names the database
 * and where it is before anything else, takes the file and the tool's options, and with clean first on takes the
 * database's name typed. Where the engine's restore makes a new database, it takes that database's name on the
 * server in place of all that, and leaves the open one as it is. A read-only session restores nothing.
 */
export function RestoreDialog({ open, round }: { open: boolean; round: number }) {
  const { connection, traits } = useWorkspace();
  const tool = useToolRun(connection.id, round);
  // The dialog turns red once its form says the restore drops what the database holds.
  const [drops, setDrops] = useState(false);
  return (
    <ToolDialog
      open={open}
      label={
        traits?.dump?.restoreNewDatabase
          ? "Restore into a new database"
          : `Restore into ${nameOf(connection.database)}`
      }
      danger={drops}
      busy={running(tool.run)}
      onClose={close}
    >
      {round > 0 && traits?.dump && (
        <Form key={round} open={open} dump={traits.dump} tool={tool} onDrops={setDrops} />
      )}
    </ToolDialog>
  );
}

function Form({
  open,
  dump,
  tool,
  onDrops,
}: {
  open: boolean;
  dump: DumpTraits;
  tool: ToolRun;
  onDrops: (drops: boolean) => void;
}) {
  const { connection } = useWorkspace();
  const { run } = tool;
  const found = useTools(connection.id, open);
  const formats = dump.formats;
  const database = nameOf(connection.database);

  const [path, setPath] = useState("");
  const [formatId, setFormatId] = useState(formats[0]?.id ?? "");
  const [on, setOn] = useState(() => startsOn(dump.switches, true));
  const [extra, setExtra] = useState("");
  const [entered, setEntered] = useState("");
  // A restore that makes a database drops nothing of the open one: it has a name to give, and none to type back.
  const anew = dump.restoreNewDatabase;
  const [target, setTarget] = useState("");
  const made = target.trim();
  const switches = offered(dump.switches, true);
  const cleans = anew ? undefined : switches.find((s) => s.id === CLEAN && on.includes(s.id));
  const clean = cleans !== undefined;
  const where =
    connection.file !== ""
      ? connection.file
      : `${connection.host}:${connection.port} as ${connection.username}`;
  const directory = dumpDirectory(connection.engine);
  useEffect(() => onDrops(clean), [clean, onDrops]);
  // The name to type is asked for under the box that asks for it, and is brought into sight as it is drawn.
  const shown = useCallback((field: HTMLElement | null) => {
    field?.scrollIntoView({ block: "center" });
  }, []);

  // A file's name says its format, which the customer may still say otherwise.
  const name = (next: string) => {
    setPath(next);
    setFormatId(formatOf(next, formats)?.id ?? formatId);
  };
  const pick = desktop()?.pickFile;
  const choose = async () => {
    const picked = await pick?.("dump");
    if (picked) {
      name(picked);
    }
  };
  const file = path.trim();
  const why = connection.readOnly
    ? "This session is read-only."
    : found.none
      ? "None of this database's tools can run."
      : file === ""
        ? dump.serverFile
          ? "Name the file on the server."
          : pick
            ? "Choose the file to restore."
            : "Name the file to restore."
        : anew && made === ""
          ? "Name the new database."
          : clean && entered !== database
            ? `Type ${database} to restore over it.`
            : "";
  const restore = () =>
    tool.start((runId, signal) =>
      client.restoreDatabase(
        {
          connectionId: connection.id,
          runId,
          path: file,
          format: formatId,
          switches: on,
          extraArguments: extra,
          targetDatabase: anew ? made : "",
        },
        { signal },
      ),
    );
  const confirmed = useConfirmedWrite();
  // Clean first has already taken the database's name typed: it is not asked twice.
  const start = () =>
    clean
      ? restore()
      : confirmed({
          title: anew ? `Restore into ${made}` : `Restore into ${database}`,
          confirmLabel: "Restore",
          lead: anew
            ? `This makes the database ${made} on the server from ${file}, with the database's own tool.`
            : `This reads ${file} into ${database} with the database's own tool, which runs whatever statements the file holds.`,
          run: restore,
        });
  // What the restore made is in the catalog only once it is read again, however the restore ended.
  const stopped = run.phase === "done" || run.phase === "failed" || run.phase === "cancelled";
  useEffect(() => {
    if (stopped) {
      void invalidateCatalog(connection.id);
    }
  }, [stopped, connection.id]);

  return (
    <>
      {run.phase === "idle" ? (
        <div className="tool-form">
          <div className="restore-target">
            <span className="engine-mark engine-mark-l" aria-hidden="true">
              {engineMark(connection.engine)}
            </span>
            <p className="restore-target-text">
              <span className="eyebrow">
                {anew ? "Restores into a new database" : "Restores into"}
              </span>
              <strong className="mono restore-target-name">
                {anew ? made || "named below" : database}
              </strong>
              <span className="mono text-quiet restore-target-where">{where}</span>
            </p>
            <span className="restore-target-chips">
              <span className="chip">{engineName(connection.engine)}</span>
              {connection.sshHost !== "" && (
                <span className="chip chip-brand">
                  <FontAwesomeIcon icon={faServer} /> {connection.sshHost}
                </span>
              )}
            </span>
          </div>
          {connection.readOnly && (
            <wa-callout variant="warning">
              <span slot="icon">
                <FontAwesomeIcon icon={faLock} />
              </span>
              This session is read-only, and a restore writes. Open {label(connection)} again
              without read-only to restore into it.
            </wa-callout>
          )}
          <ToolsNote query={found.query} tools={found.tools} />
          <PartlyNote />
          {anew && (
            <wa-input
              label="New database"
              className="mono-value"
              placeholder="A path or an alias on the server"
              autocomplete="off"
              spellcheck={false}
              required
              value={target}
              onInput={(e) => setTarget(typed(e))}
            >
              <span slot="hint">
                As the server names a database: a path on the server, or an alias of its own. The
                restore makes it, so it must not be there yet.{" "}
                <strong>{connection.database}, the database open here, is left as it is.</strong>
              </span>
            </wa-input>
          )}
          {dump.serverFile ? (
            <PathField
              label="File name on the server"
              placeholder={`${database}.dmp`}
              value={path}
              hint={`The name alone of a dump that is in the server's ${directory}: the tool reads it there, not from this machine.`}
              onChange={name}
            />
          ) : (
            <PathField
              label="File"
              placeholder={pick ? "Choose a file, or type its path" : "/path/to/a/dump"}
              value={path}
              hint={
                pick
                  ? "A dump on this machine, made by this database's own tool."
                  : "A path on the machine dbSelect runs on, to a dump made by this database's own tool."
              }
              onChange={name}
              onChoose={pick ? () => void choose() : undefined}
            />
          )}
          {opensDump(connection.engine, formatId) && !dump.serverFile && file !== "" && (
            <OpenDump
              path={file}
              label="Look inside it first"
              why="Opens the dump read-only, without a server and without restoring it"
            />
          )}
          {formats.length > 1 && (
            <FormatField formats={formats} value={formatId} onChange={setFormatId} />
          )}
          <Switches switches={switches} on={on} onChange={setOn} />
          {cleans && (
            <wa-input
              ref={shown}
              className="mono-value pop"
              label={`Type ${database} to restore over it`}
              autocomplete="off"
              spellcheck={false}
              value={entered}
              onInput={(e) => setEntered(typed(e))}
            >
              <span slot="hint">
                {cleans.label} drops what the file holds from {database} before the file makes it
                again, and cannot be undone.
              </span>
            </wa-input>
          )}
          <ExtraArguments value={extra} onChange={setExtra} />
        </div>
      ) : (
        <RunView
          run={run}
          words={{
            doing: `Restoring into ${anew ? made : database}`,
            counted: "read",
            refused: "The restore did not start",
            failed: "The restore did not finish",
            kept: anew
              ? `A restore that stops may leave ${made} half made on the server, and ${database} is as it was.`
              : "A restore that stops keeps what its tool had already committed, and nothing where it ran in one transaction.",
          }}
          done={
            anew ? (
              <span>
                <strong>Restored into a new database.</strong> It is{" "}
                <span className="mono tool-file">{made}</span>, on {where}: make a connection to it
                to open it. {database}, the database open here, is as it was.
              </span>
            ) : (
              <span>
                <strong>Restored into {database}.</strong> The tool read{" "}
                <span className="mono tool-file">{file}</span>
                {run.bytes > 0n && `, ${formatBytes(run.bytes)}`}, and the catalog is read again.
              </span>
            )
          }
          onRetry={start}
        />
      )}
      <RunFooter
        noun="restore"
        tool={tool}
        action="Restore"
        icon={faFileArrowUp}
        danger={clean}
        why={why}
        onStart={start}
        onClose={close}
      />
    </>
  );
}
