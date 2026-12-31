import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faEye } from "@fortawesome/sharp-solid-svg-icons/faEye";
import { faFileCode } from "@fortawesome/sharp-solid-svg-icons/faFileCode";
import { faFunction } from "@fortawesome/sharp-solid-svg-icons/faFunction";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { useNavigate } from "react-router";

import { type Command, useCommands } from "~/components/palette";
import { RelationKind, type Schema } from "~/gen/dbselect/v1/catalog_pb";
import { Capability, type Connection } from "~/gen/dbselect/v1/connection_pb";
import { can } from "~/lib/engine";
import { refreshSaved, subfolderOf, useFolder } from "~/lib/folder";
import { label, rememberConnection } from "~/lib/session";
import { chartIconOf, dashboardIcon, useConnectionCharts } from "./chart-list";
import { useWorkspace } from "./context";
import { useOfferedQueries } from "./query-list";
import { chartHref, dashboardHref, queryHref, routineHref, tabHref } from "./store";

/**
 * useOpenCommands offers in the palette, by name, what the workspace opens: the other open connections, then this
 * connection's saved queries, dashboards, charts, tables, and functions.
 */
export function useOpenCommands(connections: Connection[], schemas: Schema[] | undefined) {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const queries = useOfferedQueries();
  const { charts, dashboards } = useConnectionCharts();
  const folder = useFolder();
  useCommands((): Command[] => [
    ...connections
      .filter((c) => c.id !== connection.id)
      .map((c) => ({
        id: `ws:switch:${c.id}`,
        group: "Open connections",
        label: label(c),
        detail: c.database,
        icon: faPlug,
        run: () => {
          rememberConnection(c.id);
          void navigate(`/c/${c.id}`, { viewTransition: true });
        },
      })),
    ...(folder
      ? [
          {
            id: "ws:folder:read",
            group: "Saved queries",
            label: "Read the folder again",
            icon: faArrowsRotate,
            keywords: "refresh reload git pull files",
            run: () => void refreshSaved(),
          },
        ]
      : []),
    ...queries.map((q) => ({
      id: `ws:query:${q.id}`,
      group: "Saved queries",
      label: q.name,
      detail: q.file ? subfolderOf(q.id) : undefined,
      icon: faFileCode,
      run: () => {
        store.openSaved(q);
        void navigate(queryHref(connection.id, store.savedTabId(q.id)));
      },
    })),
    ...dashboards.map((d) => ({
      id: `ws:dashboard:${d.id}`,
      group: "Dashboards",
      label: d.title,
      icon: dashboardIcon,
      run: () => {
        store.openDashboard(d.id, d.title);
        void navigate(dashboardHref(connection.id, d.id));
      },
    })),
    ...charts.map((c) => ({
      id: `ws:chart:${c.id}`,
      group: "Charts",
      label: c.title,
      icon: chartIconOf(c),
      run: () => {
        store.openChart(c.id, c.title);
        void navigate(chartHref(connection.id, c.id));
      },
    })),
    ...(schemas ?? []).flatMap((schema) =>
      schema.relations.map((rel) => ({
        id: `ws:table:${schema.name}.${rel.name}`,
        group: "Tables",
        label: rel.name,
        detail: schema.name,
        icon:
          rel.kind === RelationKind.VIEW || rel.kind === RelationKind.MATERIALIZED_VIEW
            ? faEye
            : faTable,
        keywords: rel.comment,
        run: () => void navigate(tabHref(connection.id, store.openTable(schema.name, rel.name))),
      })),
    ),
    ...(can(connection, Capability.ROUTINES) ? (schemas ?? []) : []).flatMap((schema) =>
      [
        ...schema.routines.map((r) => ({ name: r.name, id: r.id, detail: `(${r.arguments})` })),
        ...schema.packages.map((p) => ({ name: p.name, id: p.name, detail: "package" })),
      ]
        .filter((r) => r.id !== "")
        .map((r) => ({
          id: `ws:routine:${schema.name}.${r.id}`,
          group: "Functions",
          label: `${schema.name}.${r.name}`,
          detail: r.detail,
          icon: faFunction,
          keywords: "function procedure routine source",
          run: () => void navigate(routineHref(connection.id, schema.name, r.id)),
        })),
    ),
  ]);
}
