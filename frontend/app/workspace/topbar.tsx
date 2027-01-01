import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faArrowRightArrowLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowRightArrowLeft";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCameraRetro } from "@fortawesome/sharp-solid-svg-icons/faCameraRetro";
import { faCalendarClock } from "@fortawesome/sharp-solid-svg-icons/faCalendarClock";
import { faCodeCompare } from "@fortawesome/sharp-solid-svg-icons/faCodeCompare";
import { faDiagramProject } from "@fortawesome/sharp-solid-svg-icons/faDiagramProject";
import { faFileArrowDown } from "@fortawesome/sharp-solid-svg-icons/faFileArrowDown";
import { faFileArrowUp } from "@fortawesome/sharp-solid-svg-icons/faFileArrowUp";
import { faFileCode } from "@fortawesome/sharp-solid-svg-icons/faFileCode";
import { faFileExport } from "@fortawesome/sharp-solid-svg-icons/faFileExport";
import { faFileLines } from "@fortawesome/sharp-solid-svg-icons/faFileLines";
import { faFlaskVial } from "@fortawesome/sharp-solid-svg-icons/faFlaskVial";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { faHeartPulse } from "@fortawesome/sharp-solid-svg-icons/faHeartPulse";
import { faLock } from "@fortawesome/sharp-solid-svg-icons/faLock";
import { faMagnifyingGlassChart } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassChart";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { faRightFromBracket } from "@fortawesome/sharp-solid-svg-icons/faRightFromBracket";
import { faServer } from "@fortawesome/sharp-solid-svg-icons/faServer";
import { faShieldCheck } from "@fortawesome/sharp-solid-svg-icons/faShieldCheck";
import { faSidebar } from "@fortawesome/sharp-solid-svg-icons/faSidebar";
import { faRightLongToLine } from "@fortawesome/sharp-solid-svg-icons/faRightLongToLine";
import { faTableRows } from "@fortawesome/sharp-solid-svg-icons/faTableRows";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { faUserLock } from "@fortawesome/sharp-solid-svg-icons/faUserLock";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useLayoutEffect, useState } from "react";
import { Link, useNavigate } from "react-router";

import { forgetConnection, syncingIn } from "~/compare/data-store";
import { convertingIn, forgetConversions } from "~/convert/store";
import { TargetDialog } from "~/convert/target-dialog";
import { AiWritesBadge } from "~/components/ai-writes";
import { AppMenu, PaletteButton } from "~/components/app-menu";
import { Mark } from "~/components/brand";
import { ConfirmDialog } from "~/components/confirm-dialog";
import { LicenseBadge } from "~/components/license";
import { acrossIcon, useAcrossCommand } from "~/across/commands";
import { ACROSS, isAcross } from "~/across/model";
import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Reasoned } from "~/components/toolbar";
import { UpdateBadge } from "~/components/update";
import { fileMark } from "~/backup/words";
import { AccessChip } from "~/access/about";
import { DumpChips } from "~/dump/status";
import { DUMP_MARK, unfinished, useDump } from "~/dump/model";
import { isWholeFile, wordOf } from "~/files/kinds";
import { isDump, isFiles } from "~/files/model";
import { Capability, McpAccess } from "~/gen/dbselect/v1/connection_pb";
import { client, errorMessage } from "~/lib/api";
import { can, engineMark, lacks } from "~/lib/engine";
import { own, selectedValue } from "~/lib/events";
import { markOf } from "~/lib/mark";
import {
  catalogQuery,
  invalidateCatalog,
  label,
  place,
  refreshSession,
  rememberConnection,
  useOpened,
  useSavedConnections,
  useSession,
} from "~/lib/session";
import { changesLabel } from "~/table/store";
import { forgetReport } from "~/report/store";
import { forgetStores } from "~/table/stores";
import { testDataWhy, useOpenTestData } from "~/test-data/entry";
import { fillingIn, forgetTestData } from "~/test-data/store";
import { DbmlDialog } from "~/tools/dbml-dialog";
import { DocumentDialog } from "~/tools/document-dialog";
import { DumpDialog } from "~/tools/dump-dialog";
import { ExportDialog } from "~/tools/export-dialog";
import type { Table } from "~/tools/model";
import {
  closeToolDialog,
  openDbml,
  openDocument,
  openDump,
  openRestore,
  openSnapshot,
  useToolDialog,
} from "~/tools/open";
import { SnapshotDialog } from "~/tools/snapshot-dialog";
import { RestoreDialog } from "~/tools/restore-dialog";
import { AILoginDialog } from "./ai-login-dialog";
import { AiReadsChip } from "./ai-reads-chip";
import { forgetTransactions, openCount, useTransactions } from "./consoles";
import { debugs, disconnectSays, useDebugging } from "~/debug/store";
import { forgetRuns } from "./forget";
import { useChangedTableCount, useWorkspace } from "./context";
import { useOpenCommands } from "./open-commands";
import { compareHref, convertHref, tabHref, type CompareView, type SourceFormat } from "./store";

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
  const workspace = useWorkspace();
  const { connection, store, pending, structure } = workspace;
  const catalog = useQuery(catalogQuery(connection.id, false));
  // The diagram opens on the schema unqualified names resolve in, else the first of the user's.
  const diagramSchema =
    connection.defaultSchema ||
    catalog.data?.schemas.find((s) => !s.system)?.name ||
    catalog.data?.schemas[0]?.name ||
    "";
  const navigate = useNavigate();
  const opened = useOpened();
  const session = useSession();

  const disconnect = useMutation({
    mutationFn: async () => {
      await debugs.stopAll(connection.id);
      return client.disconnect({ connectionId: connection.id });
    },
    onSettled: async () => {
      forgetStores(connection.id);
      forgetConnection(connection.id);
      forgetConversions(connection.id);
      forgetTestData(connection.id);
      forgetReport(connection.id);
      forgetRuns(connection.id);
      forgetTransactions(connection.id);
      await refreshSession();
      await navigate("/", { viewTransition: true });
    },
  });
  const unsaved = useChangedTableCount(workspace) > 0;
  const transactions = openCount(useTransactions(connection.id));
  const debugging = useDebugging(connection.id);
  const [confirming, setConfirming] = useState(false);
  // A data sync this connection is a side of, which closing the connection stops.
  const [syncing, setSyncing] = useState(false);
  const [converting, setConverting] = useState(false);
  const [filling, setFilling] = useState(false);
  const askDisconnect = () => {
    const writing = syncingIn(connection.id);
    const moving = convertingIn(connection.id);
    setSyncing(writing);
    setConverting(moving);
    const fills = fillingIn(connection.id);
    setFilling(fills);
    if (unsaved || transactions > 0 || debugging > 0 || writing || moving || fills) {
      setConfirming(true);
    } else {
      disconnect.mutate();
    }
  };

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
  const aiLoginOffered = can(connection, Capability.READ_ONLY_LOGIN) && connection.savedName !== "";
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
  const openDiagram = () => void navigate(tabHref(connection.id, store.openDiagram(diagramSchema)));
  const openActivity = () => void navigate(tabHref(connection.id, store.openActivity()));
  // Files opened without a form are saved through one, filled from them.
  const savesFiles = isFiles(connection) && connection.savedName === "";
  const saveFiles = () =>
    void navigate(`/connect/new?open=${encodeURIComponent(connection.id)}`, {
      viewTransition: true,
    });
  const openJobs = () => void navigate(tabHref(connection.id, store.openJobs()));
  const diagrams = can(connection, Capability.ER_DIAGRAM);
  const activity = can(connection, Capability.ACTIVITY);
  const jobs = can(connection, Capability.SERVER_JOBS);
  const openIndexReport = () => void navigate(tabHref(connection.id, store.openIndexReport()));
  const indexReports = can(connection, Capability.INDEX_REPORT);
  // A compare opens on this connection's schema as its target, its source still to pick.
  const openCompare = (view?: CompareView) =>
    void navigate(
      compareHref(connection.id, {
        source: "",
        sourceSchema: "",
        targetSchema: diagramSchema,
        view,
      }),
    );
  // The compare's pane asks for the file, so its answer opens in the tab it is for.
  const compareFile = (format: SourceFormat) =>
    void navigate(
      compareHref(connection.id, { source: "", sourceSchema: "", targetSchema: diagramSchema }),
      { state: { file: format } },
    );
  // What a server alone has is not drawn for a dump's file, and what takes all of one waits for its end.
  const dumped = isDump(connection);
  const onlySource = isWholeFile(connection);
  const unread = unfinished(useDump(connection));
  const compareWhy = lacks(connection, Capability.SCHEMA_COMPARE) || unread;
  const dataWhy = lacks(connection, Capability.DATA_COMPARE) || unread;
  // A conversion opens with this connection as its target, which is what it writes.
  const [targeting, setTargeting] = useState(false);
  const openConvert = () => {
    if (onlySource) {
      // It is only ever the source: the dialog picks the database its tables are made in.
      setTargeting(true);
      return;
    }
    void navigate(
      convertHref(connection.id, { source: "", sourceSchema: "", targetSchema: diagramSchema }),
    );
  };
  const convertWhy = onlySource
    ? unread
    : lacks(connection, Capability.CONVERT) ||
      (connection.readOnly ? "This session is read-only, so nothing is converted into it." : "");
  const fillWhy = testDataWhy(connection);
  const openTestData = useOpenTestData(connection);
  const documents = can(connection, Capability.SCHEMA_DOCUMENT);
  const saveSnapshot = () => openSnapshot({ schema: diagramSchema, choice: true });
  const documentSchema = () => openDocument({ schema: diagramSchema });
  // A database's own tool is given a saved connection's settings, which Connect once keeps none of.
  const toolsWhy = lacks(connection, Capability.DUMP_RESTORE);
  const once = connection.savedName === "";
  const dumpWhy = toolsWhy || (once ? "Save the connection to dump it." : "");
  const restoreWhy =
    toolsWhy ||
    (once
      ? "Save the connection to restore into it."
      : connection.readOnly
        ? "This session is read-only."
        : "");
  const tool = useToolDialog();
  useLayoutEffect(() => () => closeToolDialog(), []);
  const mark = markOf(connection.color);
  // With one open connection colored, every one's name starts after a swatch's place, so the names line up.
  const marked = connections.some((c) => c.color !== "");

  useCommands((): Command[] => [
    {
      id: "ws:new-query",
      group: "This connection",
      label: "New query",
      icon: faTerminal,
      keywords: "sql editor tab console",
      run: () => void navigate(tabHref(connection.id, store.newQueryTab())),
    },
    ...(diagrams && diagramSchema !== ""
      ? [
          {
            id: "ws:diagram",
            group: "This connection",
            label: "ER diagram",
            detail: diagramSchema,
            icon: faDiagramProject,
            keywords: "entity relationship foreign keys schema",
            run: openDiagram,
          },
        ]
      : []),
    ...(activity
      ? [
          {
            id: "ws:activity",
            group: "This connection",
            label: "Server activity",
            icon: faHeartPulse,
            keywords: "sessions processes running queries cancel terminate",
            run: openActivity,
          },
        ]
      : []),
    ...(jobs
      ? [
          {
            id: "ws:jobs",
            group: "This connection",
            label: "Scheduled jobs",
            icon: faCalendarClock,
            keywords: "agent cron events scheduler dbms_scheduler pg_cron",
            run: openJobs,
          },
        ]
      : []),
    ...(indexReports
      ? [
          {
            id: "ws:index-report",
            group: "This connection",
            label: "Index report",
            icon: faMagnifyingGlassChart,
            keywords: "unused duplicate missing index slow queries foreign key advisor",
            run: openIndexReport,
          },
        ]
      : []),
    ...(documents && diagramSchema !== ""
      ? [
          {
            id: "ws:document",
            group: "This connection",
            label: "Document schema…",
            detail: diagramSchema,
            icon: faFileLines,
            keywords: "documentation data dictionary html markdown export",
            run: documentSchema,
          },
        ]
      : []),
    ...(diagrams && diagramSchema !== ""
      ? [
          {
            id: "ws:dbml",
            group: "This connection",
            label: "Export as DBML…",
            detail: diagramSchema,
            icon: faFileExport,
            keywords: "dbdiagram schema copy save",
            run: () => openDbml(diagramSchema),
          },
        ]
      : []),
    ...(compareWhy === ""
      ? [
          {
            id: "ws:compare-dbml",
            group: "This connection",
            label: "Compare with a DBML file…",
            detail: diagramSchema,
            icon: faFileCode,
            keywords: "dbdiagram import read create tables from file",
            run: () => compareFile("dbml"),
          },
          {
            id: "ws:compare-snapshot",
            group: "This connection",
            label: "Compare with a schema snapshot…",
            detail: diagramSchema,
            icon: faFileCode,
            keywords: "diff file saved structure json git",
            run: () => compareFile("snapshot"),
          },
          {
            id: "ws:snapshot",
            group: "This connection",
            label: `Save snapshot of ${diagramSchema}…`,
            icon: faCameraRetro,
            keywords: "schema structure file json git compare export",
            run: saveSnapshot,
          },
          {
            id: "ws:compare",
            group: "This connection",
            label: "Compare schemas…",
            detail: diagramSchema,
            icon: faCodeCompare,
            keywords: "diff difference migrate ddl staging production sync",
            run: () => openCompare(),
          },
        ]
      : []),
    ...(dataWhy === ""
      ? [
          {
            id: "ws:compare-data",
            group: "This connection",
            label: "Compare data…",
            detail: diagramSchema,
            icon: faTableRows,
            keywords: "diff difference rows sync staging production copy tables",
            run: () => openCompare("data"),
          },
        ]
      : []),
    ...(fillWhy === "" && diagramSchema !== ""
      ? [
          {
            id: "ws:test-data",
            group: "This connection",
            label: "Generate test data",
            detail: diagramSchema,
            icon: faFlaskVial,
            keywords: "mock fake seed dummy sample fill rows",
            run: () => openTestData(diagramSchema),
          },
        ]
      : []),
    ...(convertWhy === ""
      ? [
          {
            id: "ws:convert",
            group: "This connection",
            label: onlySource ? "Convert to a database" : "Convert a database",
            detail: diagramSchema,
            icon: faRightLongToLine,
            keywords: "migrate copy move transfer engine",
            run: openConvert,
          },
        ]
      : []),
    ...(dumpWhy === ""
      ? [
          {
            id: "ws:dump",
            group: "This connection",
            label: "Dump…",
            detail: connection.database,
            icon: faFileArrowDown,
            keywords: "backup export pg_dump mysqldump archive file",
            run: () => openDump(),
          },
        ]
      : []),
    ...(restoreWhy === ""
      ? [
          {
            id: "ws:restore",
            group: "This connection",
            label: "Restore…",
            detail: connection.database,
            icon: faFileArrowUp,
            keywords: "backup import pg_restore load file",
            run: openRestore,
          },
        ]
      : []),
    ...(savesFiles
      ? [
          {
            id: "ws:save-files",
            group: "This connection",
            label: "Save as a connection…",
            icon: faFloppyDisk,
            keywords: "files keep name",
            run: saveFiles,
          },
        ]
      : []),
    {
      id: "ws:refresh",
      group: "This connection",
      label: "Refresh",
      icon: faArrowsRotate,
      keywords: "reload schemas tables",
      run: () => void invalidateCatalog(connection.id),
    },
    ...(aiLoginOffered && entry?.source.case === "fields"
      ? [
          {
            id: "ws:ai-login",
            group: "This connection",
            label: "Read-only login for AI clients…",
            icon: faUserLock,
            keywords: "mcp role user grant",
            run: () => setAILogin(true),
          },
        ]
      : []),
    {
      id: "ws:disconnect",
      group: "This connection",
      label: dumped
        ? `Close this ${wordOf(connection)}`
        : isAcross(connection)
          ? "Close"
          : "Disconnect",
      detail: label(connection),
      icon: faRightFromBracket,
      keywords: "close log out",
      run: askDisconnect,
    },
  ]);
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
          if (value === "connections") {
            void navigate("/connect", { viewTransition: true });
          } else if (value === "across") {
            openAcross();
          } else if (value === "save-files") {
            saveFiles();
          } else if (value === "ai-login") {
            setAILogin(true);
          } else if (value === "diagram") {
            openDiagram();
          } else if (value === "activity") {
            openActivity();
          } else if (value === "jobs") {
            openJobs();
          } else if (value === "index-report") {
            openIndexReport();
          } else if (value === "document") {
            documentSchema();
          } else if (value === "dbml") {
            openDbml(diagramSchema);
          } else if (value === "snapshot") {
            saveSnapshot();
          } else if (value === "compare") {
            openCompare();
          } else if (value === "compare-data") {
            openCompare("data");
          } else if (value === "test-data") {
            openTestData(diagramSchema);
          } else if (value === "convert") {
            openConvert();
          } else if (value === "dump") {
            openDump();
          } else if (value === "restore") {
            openRestore();
          } else if (value === "disconnect") {
            askDisconnect();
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
              {dumped ? fileMark(connection, DUMP_MARK) : engineMark(connection.engine)}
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
        {savesFiles && (
          <wa-dropdown-item value="save-files">
            <FontAwesomeIcon slot="icon" icon={faFloppyDisk} fixedWidth />
            Save as a connection…
          </wa-dropdown-item>
        )}
        {diagrams && (
          <wa-dropdown-item value="diagram" disabled={diagramSchema === ""}>
            <FontAwesomeIcon slot="icon" icon={faDiagramProject} fixedWidth />
            ER diagram
          </wa-dropdown-item>
        )}
        {activity && (
          <wa-dropdown-item value="activity">
            <FontAwesomeIcon slot="icon" icon={faHeartPulse} fixedWidth />
            Server activity
          </wa-dropdown-item>
        )}
        {jobs && (
          <wa-dropdown-item value="jobs">
            <FontAwesomeIcon slot="icon" icon={faCalendarClock} fixedWidth />
            Scheduled jobs
          </wa-dropdown-item>
        )}
        {indexReports && (
          <wa-dropdown-item value="index-report">
            <FontAwesomeIcon slot="icon" icon={faMagnifyingGlassChart} fixedWidth />
            Index report
          </wa-dropdown-item>
        )}
        {aiLoginOffered && (
          <wa-dropdown-item value="ai-login" disabled={entry?.source.case !== "fields"}>
            <FontAwesomeIcon slot="icon" icon={faUserLock} fixedWidth />
            <Reasoned
              why={entry?.source.case === "url" ? "Saved as a URL: edit it into fields." : ""}
            >
              Read-only login for AI clients…
            </Reasoned>
          </wa-dropdown-item>
        )}
        {!across && <wa-divider></wa-divider>}
        {!across && (
          <>
            <wa-dropdown-item value="compare" disabled={compareWhy !== ""}>
              <FontAwesomeIcon slot="icon" icon={faCodeCompare} fixedWidth />
              <Reasoned why={compareWhy}>Compare schemas…</Reasoned>
            </wa-dropdown-item>
            <wa-dropdown-item value="compare-data" disabled={dataWhy !== ""}>
              <FontAwesomeIcon slot="icon" icon={faTableRows} fixedWidth />
              <Reasoned why={dataWhy}>Compare data…</Reasoned>
            </wa-dropdown-item>
            {!dumped && (
              <wa-dropdown-item value="test-data" disabled={fillWhy !== "" || diagramSchema === ""}>
                <FontAwesomeIcon slot="icon" icon={faFlaskVial} fixedWidth />
                <Reasoned why={fillWhy}>Generate test data…</Reasoned>
              </wa-dropdown-item>
            )}
            {compareWhy === "" && (
              <wa-dropdown-item value="snapshot" disabled={diagramSchema === ""}>
                <FontAwesomeIcon slot="icon" icon={faCameraRetro} fixedWidth />
                Save schema snapshot…
              </wa-dropdown-item>
            )}
            <wa-dropdown-item value="convert" disabled={convertWhy !== ""}>
              <FontAwesomeIcon slot="icon" icon={faRightLongToLine} fixedWidth />
              <Reasoned why={convertWhy}>
                {onlySource ? "Convert to a database…" : "Convert a database…"}
              </Reasoned>
            </wa-dropdown-item>
            {diagrams && (
              <wa-dropdown-item value="dbml" disabled={diagramSchema === ""}>
                <FontAwesomeIcon slot="icon" icon={faFileExport} fixedWidth />
                Export as DBML…
              </wa-dropdown-item>
            )}
            {documents && (
              <wa-dropdown-item value="document" disabled={diagramSchema === ""}>
                <FontAwesomeIcon slot="icon" icon={faFileLines} fixedWidth />
                Document schema…
              </wa-dropdown-item>
            )}
            {!dumped && (
              <>
                <wa-dropdown-item value="dump" disabled={dumpWhy !== ""}>
                  <FontAwesomeIcon slot="icon" icon={faFileArrowDown} fixedWidth />
                  <Reasoned why={dumpWhy}>Dump…</Reasoned>
                </wa-dropdown-item>
                <wa-dropdown-item value="restore" disabled={restoreWhy !== ""}>
                  <FontAwesomeIcon slot="icon" icon={faFileArrowUp} fixedWidth />
                  <Reasoned why={restoreWhy}>Restore…</Reasoned>
                </wa-dropdown-item>
              </>
            )}
          </>
        )}
        {!across && <wa-divider></wa-divider>}
        <wa-dropdown-item value="disconnect" variant="danger">
          <FontAwesomeIcon slot="icon" icon={faRightFromBracket} fixedWidth />
          {dumped ? `Close this ${wordOf(connection)}` : across ? "Close" : "Disconnect"}
        </wa-dropdown-item>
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
      {onlySource && (
        <TargetDialog
          open={targeting}
          source={connection}
          schema={diagramSchema}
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
      <ConfirmDialog
        open={confirming}
        title="Disconnect"
        confirmLabel={
          unsaved
            ? "Discard and disconnect"
            : transactions > 0
              ? "Roll back and disconnect"
              : debugging > 0
                ? "Stop and disconnect"
                : filling
                  ? "Stop the fill and disconnect"
                  : "Stop the sync and disconnect"
        }
        busy={disconnect.isPending}
        onConfirm={() => disconnect.mutate()}
        onCancel={() => setConfirming(false)}
      >
        {unsaved && (
          <p style={{ margin: 0 }}>
            {changesLabel(pending.count() + structure.count())} of this connection will be lost. The
            database is not changed.
          </p>
        )}
        {transactions > 0 && (
          <p style={{ margin: 0 }}>
            {transactions === 1
              ? "A query tab's open transaction will be rolled back."
              : `${transactions} query tabs' open transactions will be rolled back.`}
          </p>
        )}
        {debugging > 0 && <p style={{ margin: 0 }}>{disconnectSays(connection.id)}</p>}
        {filling && (
          <p style={{ margin: 0 }}>
            Test data is being filled into this connection. Disconnecting stops the fill, and
            nothing of it is kept: every table goes back to as it was.
          </p>
        )}
        {converting && (
          <p style={{ margin: 0 }}>
            A conversion that reads or writes this connection is under way. Disconnecting stops it:
            finished tables stay in its target, and the table being copied is dropped.
          </p>
        )}
        {syncing && (
          <p style={{ margin: 0 }}>
            A data sync that reads or writes this connection is under way. Disconnecting stops it:
            it is one transaction, rolled back unless it has ended.
          </p>
        )}
      </ConfirmDialog>
    </header>
  );
}
