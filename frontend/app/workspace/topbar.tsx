import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faArrowRightArrowLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowRightArrowLeft";
import { faLock } from "@fortawesome/sharp-solid-svg-icons/faLock";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { faServer } from "@fortawesome/sharp-solid-svg-icons/faServer";
import { faShieldCheck } from "@fortawesome/sharp-solid-svg-icons/faShieldCheck";
import { faSidebar } from "@fortawesome/sharp-solid-svg-icons/faSidebar";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Fragment, useLayoutEffect, useState } from "react";
import { Link, useNavigate } from "react-router";

import { TargetDialog } from "~/convert/target-dialog";
import { AiWritesBadge } from "~/components/ai-writes";
import { AppMenu, PaletteButton } from "~/components/app-menu";
import { Mark } from "~/components/brand";
import { LicenseBadge } from "~/components/license";
import { acrossIcon, useAcrossCommand } from "~/across/commands";
import { ACROSS, isAcross } from "~/across/model";
import { useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Reasoned } from "~/components/toolbar";
import { UpdateBadge } from "~/components/update";
import { AccessChip } from "~/access/about";
import { DumpChips } from "~/dump/status";
import { unfinished, useDump } from "~/dump/model";
import { isWholeFile } from "~/files/kinds";
import { openLetters } from "~/files/letters";
import { Capability, McpAccess } from "~/gen/dbselect/v1/connection_pb";
import { client, errorMessage } from "~/lib/api";
import { can } from "~/lib/engine";
import { own, selectedValue } from "~/lib/events";
import { markOf } from "~/lib/mark";
import {
  catalogQuery,
  label,
  place,
  rememberConnection,
  useOpened,
  useSavedConnections,
  useSession,
} from "~/lib/session";
import { DbmlDialog } from "~/tools/dbml-dialog";
import { DocumentDialog } from "~/tools/document-dialog";
import { DumpDialog } from "~/tools/dump-dialog";
import { ExportDialog } from "~/tools/export-dialog";
import type { Table } from "~/tools/model";
import { closeToolDialog, useToolDialog } from "~/tools/open";
import { SnapshotDialog } from "~/tools/snapshot-dialog";
import { RestoreDialog } from "~/tools/restore-dialog";
import { AILoginDialog } from "./ai-login-dialog";
import { AiReadsChip } from "./ai-reads-chip";
import { commandsOf, connectionActions, menuOf } from "./connection-actions";
import { useWorkspace } from "./context";
import { useDisconnect } from "./disconnect";
import { useOpenCommands } from "./open-commands";

const NO_TABLES: Table[] = [];

/**
 * TopBar is the workspace's one bar: the sidebar's toggle, the connection and everything that is the
 * connection's under its name, what is true of it in chips, then an update, the license, the search, and the
 * app's menu. A colored connection's bar wears its band: the color along the bar's top edge, and the
 * connection's name on the color, in the ink that reads on it.
 */
export function TopBar({
  sidebarOpen,
  onToggleSidebar,
}: {
  sidebarOpen: boolean;
  onToggleSidebar: () => void;
}) {
  const { connection, store } = useWorkspace();
  const catalog = useQuery(catalogQuery(connection.id, false));
  // What is done with a schema starts on the one unqualified names resolve in, else the first of the user's.
  const schema =
    connection.defaultSchema ||
    catalog.data?.schemas.find((s) => !s.system)?.name ||
    catalog.data?.schemas[0]?.name ||
    "";
  const navigate = useNavigate();
  const opened = useOpened();
  const session = useSession();

  const saved = useSavedConnections();
  const entry = saved.data?.connections.find((c) => c.name === connection.savedName);
  // An AI login of its own is not the window's, so the window's privilege says nothing of it.
  const aiReadOnly =
    (entry?.mcpAccess === McpAccess.READ_ONLY || entry?.mcpAccess === McpAccess.APPROVE_WRITES) &&
    !entry.mcpLogin;
  const aiReads = useQuery({
    queryKey: ["aiReadOnly", connection.id],
    queryFn: () => client.checkAiReadOnly({ connectionId: connection.id }),
    enabled: aiReadOnly,
  });
  const aiRefused = aiReadOnly && aiReads.data?.refused ? aiReads.data : undefined;
  const [aiLogin, setAILogin] = useState(false);
  const connections = session.data?.connections ?? [connection];
  const [menuOpen, setMenuOpen] = useState(false);
  const databases = useQuery({
    queryKey: ["databases", connection.id],
    queryFn: () => client.listDatabases({ connectionId: connection.id }),
    enabled: menuOpen && !isAcross(connection),
    staleTime: 60_000,
  });
  const clone = useMutation({
    mutationFn: (database: string) =>
      client.connect({
        source: { case: "clone", value: { connectionId: connection.id, database } },
        readOnly: connection.readOnly,
      }),
    onSuccess: (response) => opened(response.connection),
    onError: (err) => notify(errorMessage(err), "danger", 6000),
  });
  // A whole file is only ever the source of a conversion: the dialog picks the database its tables are made in.
  const [targeting, setTargeting] = useState(false);
  const disconnect = useDisconnect();
  const actions = connectionActions({
    connection,
    saved: entry,
    schema,
    unread: unfinished(useDump(connection)),
    store,
    navigate,
    ask: {
      disconnect: disconnect.ask,
      aiLogin: () => setAILogin(true),
      convertTarget: () => setTargeting(true),
    },
  });
  const tool = useToolDialog();
  useLayoutEffect(() => () => closeToolDialog(), []);
  const mark = markOf(connection.color);
  // With one open connection colored, every one's name starts after a swatch's place, so the names line up.
  const marked = connections.some((c) => c.color !== "");

  const menu = menuOf(actions);
  useCommands(() => commandsOf(actions));
  useOpenCommands(connections, catalog.data?.schemas);
  // The query across connections is one of the open connections once it is open, and is offered until then.
  const across = isAcross(connection);
  const acrossOpen = connections.some(isAcross);
  const openAcross = useAcrossCommand("Open connections", !acrossOpen);

  return (
    <header className="topbar" {...mark}>
      <wa-button
        id="sidebar-toggle"
        appearance="plain"
        size="s"
        className="appbar-button"
        aria-expanded={sidebarOpen}
        aria-controls="sidebar"
        onClick={onToggleSidebar}
      >
        <FontAwesomeIcon icon={faSidebar} />
        <span className="wa-visually-hidden">Sidebar</span>
      </wa-button>
      <wa-tooltip for="sidebar-toggle">{sidebarOpen ? "Hide" : "Show"} the sidebar</wa-tooltip>
      <Link
        to="/connect"
        className="topbar-home"
        aria-label="Connections"
        title="Connections"
        viewTransition
      >
        <Mark />
      </Link>
      <wa-dropdown
        className="topbar-connection"
        onwa-show={own(() => setMenuOpen(true))}
        onwa-select={(e) => {
          const value = selectedValue(e);
          const action = menu.flat().find(({ id }) => id === value);
          if (action) {
            action.run();
          } else if (value === "connections") {
            void navigate("/connect", { viewTransition: true });
          } else if (value === "across") {
            openAcross();
          } else if (value.startsWith("db:")) {
            clone.mutate(value.slice(3));
          } else if (value !== connection.id && value !== "") {
            rememberConnection(value);
            void navigate(`/c/${value}`, { viewTransition: true });
          }
        }}
      >
        <wa-button
          slot="trigger"
          appearance={mark ? "accent" : "plain"}
          size="s"
          with-caret
          className="connection-switch"
        >
          <span className="connection-switch-face">
            <span className="engine-mark" aria-hidden="true">
              {openLetters(connection)}
            </span>
            <span className="connection-switch-text">
              <strong className="truncate">{label(connection)}</strong>
              <span className="connection-switch-identity mono truncate">{place(connection)}</span>
            </span>
          </span>
        </wa-button>
        <span className="eyebrow menu-label">Open connections</span>
        {connections.map((c) => (
          <wa-dropdown-item
            key={c.id}
            value={c.id}
            type="checkbox"
            checked={c.id === connection.id}
          >
            {marked && (
              <span
                slot="icon"
                className="mark-swatch"
                aria-hidden="true"
                {...markOf(c.color)}
              ></span>
            )}
            {label(c)}
            <span slot="details" className="text-quiet mono">
              {c.database}
            </span>
          </wa-dropdown-item>
        ))}
        <wa-dropdown-item value="connections">
          <FontAwesomeIcon slot="icon" icon={faPlug} fixedWidth />
          All connections…
        </wa-dropdown-item>
        {!acrossOpen && (
          <wa-dropdown-item value="across">
            <FontAwesomeIcon slot="icon" icon={acrossIcon} fixedWidth />
            {ACROSS}
          </wa-dropdown-item>
        )}
        <wa-divider></wa-divider>
        <span className="eyebrow menu-label">{label(connection)}</span>
        {can(connection, Capability.OTHER_DATABASES) && (
          <wa-dropdown-item value="">
            <FontAwesomeIcon slot="icon" icon={faArrowRightArrowLeft} fixedWidth />
            Switch database
            {(databases.data?.databases ?? []).map((db) => (
              <wa-dropdown-item
                key={db.name}
                slot="submenu"
                value={`db:${db.name}`}
                disabled={db.current || !db.allowConnections}
              >
                {db.name}
                <span slot="details" className="text-quiet">
                  {db.current ? "current" : db.owner}
                </span>
              </wa-dropdown-item>
            ))}
            {databases.isPending && (
              <wa-dropdown-item slot="submenu" disabled>
                Loading…
              </wa-dropdown-item>
            )}
          </wa-dropdown-item>
        )}
        {menu.map((part, i) => (
          <Fragment key={i}>
            {i > 0 && !across && <wa-divider></wa-divider>}
            {part.map(({ id, label: name, icon, disabled, why }) => (
              <wa-dropdown-item
                key={id}
                value={id}
                disabled={disabled}
                variant={id === "disconnect" ? "danger" : undefined}
              >
                <FontAwesomeIcon slot="icon" icon={icon} fixedWidth />
                <Reasoned why={why}>{name}</Reasoned>
              </wa-dropdown-item>
            ))}
          </Fragment>
        ))}
      </wa-dropdown>
      <div
        className="topbar-chips"
        // A chip the bar has no room for comes into sight while it has the focus: it goes back after.
        onBlur={(event) => {
          event.currentTarget.scrollTop = 0;
        }}
      >
        <DumpChips />
        <AccessChip />
        {connection.readOnly && (
          <span className="chip chip-warning">
            <FontAwesomeIcon icon={faLock} /> read-only
          </span>
        )}
        {connection.confirmWrites && (
          <>
            <span id="confirm-writes-badge" className="chip" tabIndex={0}>
              <FontAwesomeIcon icon={faShieldCheck} />
              <span className="chip-long">confirm writes</span>
              <span className="chip-short">confirm</span>
            </span>
            <wa-tooltip for="confirm-writes-badge">
              Confirm writes: dbSelect asks before anything that may write runs on this connection
              from this window, and shows what will run.
            </wa-tooltip>
          </>
        )}
        {aiRefused && <AiReadsChip onOpen={() => setAILogin(true)} />}
        {connection.privileged && aiReadOnly && !aiRefused && (
          <>
            <span id="privileged-badge" className="chip chip-danger" tabIndex={0}>
              <FontAwesomeIcon icon={faTriangleExclamation} />
              <span className="chip-long">AI read-only: privileged login</span>
              <span className="chip-short">AI: privileged</span>
            </span>
            <wa-tooltip for="privileged-badge">
              AI read-only: privileged login. This login can end other sessions and read or write
              the server's files, which read-only does not stop. Give AI access a database user
              without those powers.
            </wa-tooltip>
          </>
        )}
        {connection.sshHost !== "" && (
          <span className="chip chip-brand">
            <FontAwesomeIcon icon={faServer} /> {connection.sshHost}
          </span>
        )}
      </div>
      <div className="topbar-end">
        <AiWritesBadge />
        <UpdateBadge />
        <LicenseBadge />
        <PaletteButton />
        <AppMenu />
      </div>
      <AILoginDialog
        connection={connection}
        store={store}
        open={aiLogin}
        refused={aiRefused}
        onClose={() => setAILogin(false)}
      />
      {isWholeFile(connection) && (
        <TargetDialog
          open={targeting}
          source={connection}
          schema={schema}
          onClose={() => setTargeting(false)}
        />
      )}
      <DumpDialog
        open={tool.asked?.kind === "dump"}
        round={tool.round}
        tables={tool.asked?.kind === "dump" ? tool.asked.tables : NO_TABLES}
      />
      <RestoreDialog open={tool.asked?.kind === "restore"} round={tool.round} />
      <DocumentDialog
        open={tool.asked?.kind === "document"}
        round={tool.round}
        documented={tool.asked?.kind === "document" ? tool.asked.documented : undefined}
      />
      <DbmlDialog
        open={tool.asked?.kind === "dbml"}
        round={tool.round}
        schema={tool.asked?.kind === "dbml" ? tool.asked.schema : undefined}
      />
      <SnapshotDialog
        open={tool.asked?.kind === "snapshot"}
        round={tool.round}
        snapped={tool.asked?.kind === "snapshot" ? tool.asked.snapped : undefined}
      />
      <ExportDialog
        open={tool.asked?.kind === "export"}
        round={tool.round}
        statement={tool.asked?.kind === "export" ? tool.asked.statement : undefined}
      />
      {disconnect.dialog}
    </header>
  );
}
