import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCalendarClock } from "@fortawesome/sharp-solid-svg-icons/faCalendarClock";
import { faCameraRetro } from "@fortawesome/sharp-solid-svg-icons/faCameraRetro";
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
import { faMagnifyingGlassChart } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassChart";
import { faRightFromBracket } from "@fortawesome/sharp-solid-svg-icons/faRightFromBracket";
import { faRightLongToLine } from "@fortawesome/sharp-solid-svg-icons/faRightLongToLine";
import { faTableRows } from "@fortawesome/sharp-solid-svg-icons/faTableRows";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { faUserLock } from "@fortawesome/sharp-solid-svg-icons/faUserLock";
import type { NavigateFunction } from "react-router";

import { isAcross } from "~/across/model";
import type { Command } from "~/components/palette";
import { isWholeFile, wordOf } from "~/files/kinds";
import { isDump, isFiles } from "~/files/model";
import { Capability, type Connection, type SavedConnection } from "~/gen/dbselect/v1/connection_pb";
import { can, lacks } from "~/lib/engine";
import { invalidateCatalog, label } from "~/lib/session";
import { testDataWhy } from "~/test-data/entry";
import { openDbml, openDocument, openDump, openRestore, openSnapshot } from "~/tools/open";
import {
  compareHref,
  convertHref,
  tabHref,
  testDataHref,
  type CompareView,
  type SourceFormat,
  type Tab,
  type WorkspaceStore,
} from "./store";

/** ConnectionAction is one thing done with a whole connection, as its menu and the command palette both offer it. */
interface ConnectionAction {
  label: string;
  /** palette is what the palette calls it, where that is not its label. */
  palette?: string;
  /** detail follows the name in the palette. */
  detail?: string;
  keywords?: string;
  icon: IconDefinition;
  /** offered is false where there is no such thing for the connection: neither shows it. */
  offered?: boolean;
  /** off is one that cannot be done now: the menu disables it, and the palette leaves it out. */
  off?: boolean;
  /** why turns it off too, and says so under its name in the menu. */
  why?: string;
  run: () => void;
}

/** menuParts are the actions of the connection's menu, a divider between two parts. The palette has others besides. */
const menuParts = [
  ["save-files", "diagram", "activity", "jobs", "index-report", "ai-login"],
  [
    "compare",
    "compare-data",
    "test-data",
    "snapshot",
    "convert",
    "dbml",
    "document",
    "dump",
    "restore",
  ],
  ["disconnect"],
] as const;

type MenuId = (typeof menuParts)[number][number];
type PaletteId = "new-query" | "compare-dbml" | "compare-snapshot" | "refresh";

export type ConnectionActions = Record<MenuId | PaletteId, ConnectionAction>;

/** connectionActions are all there is to do with a connection, in the palette's order. */
export function connectionActions({
  connection,
  saved,
  schema,
  unread,
  store,
  navigate,
  ask,
}: {
  connection: Connection;
  /** saved is the connection as it is kept, where it is and once that is read. */
  saved: SavedConnection | undefined;
  /** schema is the one an action starts on, empty until the catalog is read. */
  schema: string;
  /** unread says that a dump is still read, which what takes all of it waits for. */
  unread: string;
  store: WorkspaceStore;
  navigate: NavigateFunction;
  /** ask opens the dialogs that are the top bar's own. */
  ask: { disconnect: () => void; aiLogin: () => void; convertTarget: () => void };
}): ConnectionActions {
  const has = (capability: Capability) => can(connection, capability);
  const openTab = (tab: Tab) => void navigate(tabHref(connection.id, tab));
  // A compare opens on this connection's schema as its target, its source still to pick.
  const compared = { source: "", sourceSchema: "", targetSchema: schema };
  const compare = (view?: CompareView) =>
    void navigate(compareHref(connection.id, { ...compared, view }));
  // The compare's pane asks for the file, so its answer opens in the tab it is for.
  const compareFile = (format: SourceFormat) =>
    void navigate(compareHref(connection.id, compared), { state: { file: format } });

  // What a server alone has is not drawn for a dump's file, and a whole file is only ever a conversion's source.
  const dumped = isDump(connection);
  const onlySource = isWholeFile(connection);
  const noSchema = schema === "";
  const isSaved = connection.savedName !== "";
  const compareWhy = lacks(connection, Capability.SCHEMA_COMPARE) || unread;
  // A database's own tool is given a saved connection's settings, which Connect once keeps none of.
  const toolWhy = (unsaved: string) =>
    lacks(connection, Capability.DUMP_RESTORE) || (isSaved ? "" : unsaved);

  return {
    "new-query": {
      label: "New query",
      icon: faTerminal,
      keywords: "sql editor tab console",
      run: () => openTab(store.newQueryTab()),
    },
    diagram: {
      label: "ER diagram",
      detail: schema,
      icon: faDiagramProject,
      keywords: "entity relationship foreign keys schema",
      offered: has(Capability.ER_DIAGRAM),
      off: noSchema,
      run: () => openTab(store.openDiagram(schema)),
    },
    activity: {
      label: "Server activity",
      icon: faHeartPulse,
      keywords: "sessions processes running queries cancel terminate",
      offered: has(Capability.ACTIVITY),
      run: () => openTab(store.openActivity()),
    },
    jobs: {
      label: "Scheduled jobs",
      icon: faCalendarClock,
      keywords: "agent cron events scheduler dbms_scheduler pg_cron",
      offered: has(Capability.SERVER_JOBS),
      run: () => openTab(store.openJobs()),
    },
    "index-report": {
      label: "Index report",
      icon: faMagnifyingGlassChart,
      keywords: "unused duplicate missing index slow queries foreign key advisor",
      offered: has(Capability.INDEX_REPORT),
      run: () => openTab(store.openIndexReport()),
    },
    document: {
      label: "Document schema…",
      detail: schema,
      icon: faFileLines,
      keywords: "documentation data dictionary html markdown export",
      offered: has(Capability.SCHEMA_DOCUMENT),
      off: noSchema,
      run: () => openDocument({ schema }),
    },
    dbml: {
      label: "Export as DBML…",
      detail: schema,
      icon: faFileExport,
      keywords: "dbdiagram schema copy save",
      offered: has(Capability.ER_DIAGRAM),
      off: noSchema,
      run: () => openDbml(schema),
    },
    "compare-dbml": {
      label: "Compare with a DBML file…",
      detail: schema,
      icon: faFileCode,
      keywords: "dbdiagram import read create tables from file",
      why: compareWhy,
      run: () => compareFile("dbml"),
    },
    "compare-snapshot": {
      label: "Compare with a schema snapshot…",
      detail: schema,
      icon: faFileCode,
      keywords: "diff file saved structure json git",
      why: compareWhy,
      run: () => compareFile("snapshot"),
    },
    snapshot: {
      label: "Save schema snapshot…",
      palette: `Save snapshot of ${schema}…`,
      icon: faCameraRetro,
      keywords: "schema structure file json git compare export",
      offered: compareWhy === "",
      off: noSchema,
      run: () => openSnapshot({ schema, choice: true }),
    },
    compare: {
      label: "Compare schemas…",
      detail: schema,
      icon: faCodeCompare,
      keywords: "diff difference migrate ddl staging production sync",
      offered: !isAcross(connection),
      why: compareWhy,
      run: () => compare(),
    },
    "compare-data": {
      label: "Compare data…",
      detail: schema,
      icon: faTableRows,
      keywords: "diff difference rows sync staging production copy tables",
      offered: !isAcross(connection),
      why: lacks(connection, Capability.DATA_COMPARE) || unread,
      run: () => compare("data"),
    },
    "test-data": {
      label: "Generate test data…",
      palette: "Generate test data",
      detail: schema,
      icon: faFlaskVial,
      keywords: "mock fake seed dummy sample fill rows",
      offered: !isAcross(connection) && !dumped,
      off: noSchema,
      why: testDataWhy(connection),
      run: () => void navigate(testDataHref(connection.id, schema)),
    },
    convert: {
      label: onlySource ? "Convert to a database…" : "Convert a database…",
      palette: onlySource ? "Convert to a database" : "Convert a database",
      detail: schema,
      icon: faRightLongToLine,
      keywords: "migrate copy move transfer engine",
      offered: !isAcross(connection),
      why: onlySource
        ? unread
        : lacks(connection, Capability.CONVERT) ||
          (connection.readOnly
            ? "This session is read-only, so nothing is converted into it."
            : ""),
      // A conversion opens with this connection as its target, which is what it writes. A whole file's asks for one.
      run: () =>
        onlySource ? ask.convertTarget() : void navigate(convertHref(connection.id, compared)),
    },
    dump: {
      label: "Dump…",
      detail: connection.database,
      icon: faFileArrowDown,
      keywords: "backup export pg_dump mysqldump archive file",
      offered: !isAcross(connection) && !dumped,
      why: toolWhy("Save the connection to dump it."),
      run: () => openDump(),
    },
    restore: {
      label: "Restore…",
      detail: connection.database,
      icon: faFileArrowUp,
      keywords: "backup import pg_restore load file",
      offered: !isAcross(connection) && !dumped,
      why:
        toolWhy("Save the connection to restore into it.") ||
        (connection.readOnly ? "This session is read-only." : ""),
      run: openRestore,
    },
    // Files opened without a form are saved through one, filled from them.
    "save-files": {
      label: "Save as a connection…",
      icon: faFloppyDisk,
      keywords: "files keep name",
      offered: isFiles(connection) && !isSaved,
      run: () =>
        void navigate(`/connect/new?open=${encodeURIComponent(connection.id)}`, {
          viewTransition: true,
        }),
    },
    refresh: {
      label: "Refresh",
      icon: faArrowsRotate,
      keywords: "reload schemas tables",
      run: () => void invalidateCatalog(connection.id),
    },
    "ai-login": {
      label: "Read-only login for AI clients…",
      icon: faUserLock,
      keywords: "mcp role user grant",
      offered: has(Capability.READ_ONLY_LOGIN) && isSaved,
      off: saved?.source.case !== "fields",
      why: saved?.source.case === "url" ? "Saved as a URL: edit it into fields." : "",
      run: ask.aiLogin,
    },
    disconnect: {
      label: dumped
        ? `Close this ${wordOf(connection)}`
        : isAcross(connection)
          ? "Close"
          : "Disconnect",
      detail: label(connection),
      icon: faRightFromBracket,
      keywords: "close log out",
      run: ask.disconnect,
    },
  };
}

/** isOff reports an action that cannot be done now. */
function isOff({ off, why }: ConnectionAction): boolean {
  return off === true || (why ?? "") !== "";
}

/** menuOf are the parts of a connection's menu, each item with whether it is disabled. */
export function menuOf(actions: ConnectionActions) {
  return menuParts.map((part) =>
    part
      .map((id) => ({ ...actions[id], id, disabled: isOff(actions[id]) }))
      .filter((action) => action.offered !== false),
  );
}

/** commandsOf are the palette's: what can be done now. */
export function commandsOf(actions: ConnectionActions): Command[] {
  return Object.entries(actions)
    .filter(([, action]) => action.offered !== false && !isOff(action))
    .map(([id, { label, palette, detail, icon, keywords, run }]) => ({
      id: `ws:${id}`,
      group: "This connection",
      label: palette ?? label,
      detail,
      icon,
      keywords,
      run,
    }));
}
