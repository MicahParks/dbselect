import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faCodeCompare } from "@fortawesome/sharp-solid-svg-icons/faCodeCompare";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { useLocation, useNavigate } from "react-router";

import { forgetTab } from "~/compare/data-store";
import { DataView } from "~/compare/data-view";
import { FILES_SCHEMA, fileCompareHref, fileSides, sourceFile } from "~/compare/files";
import { CompareFrame, type Frame } from "~/compare/frame";
import type { Picked } from "~/compare/sides";
import { StructureView } from "~/compare/structure-view";
import { EmptyState } from "~/components/feedback";
import { isDataFiles } from "~/files/model";
import { Capability, type Connection } from "~/gen/dbselect/v1/connection_pb";
import { can, lacks } from "~/lib/engine";
import { catalogQuery, label, rememberConnection, useSession } from "~/lib/session";
import { useWorkspace } from "~/workspace/context";
import {
  compareHref,
  comparisonOf,
  tabShown,
  type CompareView,
  type Comparison,
  type WorkspaceStore,
} from "~/workspace/store";

const capabilities: Record<CompareView, Capability> = {
  structure: Capability.SCHEMA_COMPARE,
  data: Capability.DATA_COMPARE,
};

/** named is a schema as a compare names it: by its connection too, where the other side's is another. */
function named(connection: Connection | undefined, schema: string, other: Connection | undefined) {
  if (connection && isDataFiles(connection)) {
    return label(connection);
  }
  return connection && other && connection.id !== other.id
    ? `${label(connection)}.${schema}`
    : schema;
}

/** openLabel is the name an open compare's tab already has for its source, for one whose connection has closed. */
function openLabel(
  store: WorkspaceStore,
  connectionId: string,
  location: { pathname: string; search: string },
) {
  const tab = store.snapshot().find((t) => tabShown(connectionId, t, location));
  return tab?.kind === "compare" ? tab.sourceLabel : "";
}

/**
 * CompareTab compares two schemas, in one of two views its address names: their structure, or the rows of their
 * tables. It is a tab of its target's workspace, since that is the database a compare changes: picking another
 * connection's schema as the target, or swapping the sides of two connections, moves it to that connection's
 * workspace, and a file as the target moves it out of any.
 */
export default function CompareTab() {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const location = useLocation();
  const asked = useMemo(() => comparisonOf(location.search), [location.search]);
  const file = useMemo(() => sourceFile(asked), [asked]);
  // A file holds no rows.
  const view = file ? "structure" : (asked.view ?? "structure");
  // Rows are compared across engines; a structure within one, though a source picked for its rows stays named.
  const peers = (useSession().data?.connections ?? [connection]).filter((c) =>
    view === "data"
      ? can(c, Capability.DATA_COMPARE)
      : c.engine === connection.engine || c.id === asked.source,
  );
  const catalog = useQuery(catalogQuery(connection.id, false));
  const fallback =
    connection.defaultSchema || catalog.data?.schemas.find((s) => !s.system)?.name || "";

  const from = [connection, ...peers].find((c) => c.id === (asked.source || connection.id));
  const onlySchema = from && isDataFiles(from) ? FILES_SCHEMA : "";
  // The workspace's own connection as a source has no name, so one compare has one address.
  const comparison = useMemo<Comparison>(
    () => ({
      ...asked,
      source: asked.source === connection.id ? "" : asked.source,
      sourceSchema: asked.sourceSchema || onlySchema,
      targetSchema: asked.targetSchema || fallback,
    }),
    [asked, connection.id, fallback, onlySchema],
  );
  const href = compareHref(connection.id, comparison);
  const stale =
    asked.source !== comparison.source ||
    asked.sourceSchema !== comparison.sourceSchema ||
    asked.targetSchema !== comparison.targetSchema;
  useEffect(() => {
    if (stale) {
      void navigate(href, { replace: true });
    }
  }, [stale, href, navigate]);

  const source = file
    ? undefined
    : comparison.source === ""
      ? connection
      : peers.find((c) => c.id === comparison.source);
  const sourceLabel =
    file || comparison.source === ""
      ? ""
      : source
        ? label(source)
        : openLabel(store, connection.id, location);
  // A compare is a tab once its target is known: the default schema may wait for the catalog.
  const settled = comparison.targetSchema !== "" || !catalog.isPending;
  useEffect(() => {
    if (settled) {
      store.openCompare(comparison, sourceLabel);
    }
  }, [store, comparison, sourceLabel, settled]);

  /** pick opens the compare of other schemas in this one's place, in the workspace of whichever is its target. */
  const pick = (next: Picked) => {
    // A file is a table of its own connection alone: another target has none of that name.
    const crosses =
      next.target !== connection.id &&
      [connection, ...peers].some(
        (c) => (c === connection || c.id === next.target) && isDataFiles(c),
      );
    const to: Comparison = {
      source: next.source === next.target ? "" : next.source,
      // A connection of files has one schema, and a compare one address.
      sourceSchema:
        next.sourceSchema ||
        ([connection, ...peers].some((c) => c.id === next.source && isDataFiles(c))
          ? FILES_SCHEMA
          : ""),
      targetSchema: next.targetSchema,
      ...(next.file ? { file: next.file } : {}),
      view: comparison.view,
      table: next.table ?? (crosses ? undefined : comparison.table),
      ...(next.sourceTable ? { sourceTable: next.sourceTable } : {}),
    };
    const shown = store.snapshot().find((t) => tabShown(connection.id, t, location));
    if (shown) {
      // The rows compared were of the schemas the tab had: they are let go of with them.
      forgetTab(connection.id, shown.id);
    }
    if (next.targetFile !== undefined) {
      if (shown) {
        store.close(shown.id);
      }
      const { source, sourceSchema, targetFile: target } = next;
      const to = { target, file: next.file?.path ?? "", source, sourceSchema };
      void navigate(fileCompareHref(to), { viewTransition: true });
      return;
    }
    if (next.target === connection.id) {
      const peer = peers.find((c) => c.id === to.source);
      store.openCompare(to, peer ? label(peer) : "", shown?.id);
      void navigate(compareHref(connection.id, to), { replace: true });
      return;
    }
    if (shown) {
      store.close(shown.id);
    }
    rememberConnection(next.target);
    void navigate(compareHref(next.target, to), { viewTransition: true });
  };
  const show = (next: CompareView) =>
    void navigate(compareHref(connection.id, { ...comparison, view: next }), { replace: true });

  const { sourceSchema, targetSchema } = comparison;
  const picked =
    targetSchema !== "" && (file !== undefined || (source !== undefined && sourceSchema !== ""));
  const frame: Frame = {
    view,
    onView: show,
    comparison,
    source,
    file,
    peers,
    targetSchemas: catalog.data?.schemas.map((s) => s.name),
    sourceName: file ? file.name : named(source, sourceSchema, connection),
    targetName: named(connection, targetSchema, source),
    picked,
    files: fileSides(source, connection),
    same: picked && source?.id === connection.id && sourceSchema === targetSchema,
    onPick: pick,
  };

  const other = view === "data" ? "structure" : "data";
  if (!can(connection, capabilities[view])) {
    return (
      <CompareFrame frame={frame} busy={false}>
        <div className="pane-state">
          <EmptyState
            icon={faCodeCompare}
            title={
              view === "data"
                ? "No data compare on this connection"
                : "No schema compare on this connection"
            }
            actions={
              can(connection, capabilities[other]) && (
                <wa-button appearance="outlined" onClick={() => show(other)}>
                  Compare the {other}
                </wa-button>
              )
            }
          >
            {lacks(connection, capabilities[view])}
          </EmptyState>
        </div>
      </CompareFrame>
    );
  }
  return view === "data" ? (
    <DataView key={href} frame={frame} />
  ) : (
    <StructureView key={href} frame={frame} />
  );
}
