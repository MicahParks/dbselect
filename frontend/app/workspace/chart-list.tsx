import { faChartArea } from "@fortawesome/sharp-solid-svg-icons/faChartArea";
import { faChartColumn } from "@fortawesome/sharp-solid-svg-icons/faChartColumn";
import { faChartLine } from "@fortawesome/sharp-solid-svg-icons/faChartLine";
import { faChartPie } from "@fortawesome/sharp-solid-svg-icons/faChartPie";
import { faChartRadar } from "@fortawesome/sharp-solid-svg-icons/faChartRadar";
import { faChartScatter } from "@fortawesome/sharp-solid-svg-icons/faChartScatter";
import { faChartScatterBubble } from "@fortawesome/sharp-solid-svg-icons/faChartScatterBubble";
import { faGrid2 } from "@fortawesome/sharp-solid-svg-icons/faGrid2";
import { useQuery } from "@tanstack/react-query";

import { type Chart, ChartType } from "~/gen/dbselect/v1/chart_pb";
import type { FolderFile } from "~/gen/dbselect/v1/folder_pb";
import { chartsQuery } from "~/lib/charts";
import { dashboardsQuery } from "~/lib/dashboards";
import { type Badge, runsOn, stateBadge, useFolder } from "~/lib/folder";
import { useWorkspace } from "./context";
import { filed } from "./filed";
import { SideList } from "./side-list";
import { chartHref, dashboardHref } from "./store";

export const chartIcons: Record<ChartType, typeof faChartColumn> = {
  [ChartType.UNSPECIFIED]: faChartColumn,
  [ChartType.BAR]: faChartColumn,
  [ChartType.LINE]: faChartLine,
  [ChartType.AREA]: faChartArea,
  [ChartType.SCATTER]: faChartScatter,
  [ChartType.BUBBLE]: faChartScatterBubble,
  [ChartType.PIE]: faChartPie,
  [ChartType.DOUGHNUT]: faChartPie,
  [ChartType.POLAR_AREA]: faChartPie,
  [ChartType.RADAR]: faChartRadar,
};

/** chartIconOf is a chart's icon, by its type. */
export function chartIconOf(chart: Chart) {
  return chartIcons[chart.spec?.type ?? ChartType.UNSPECIFIED];
}

export const dashboardIcon = faGrid2;

/** useConnectionCharts is this connection's charts and dashboards, saved or not, in the server's order. */
export function useConnectionCharts() {
  const { connection } = useWorkspace();
  const enabled = connection.savedName !== "";
  const mine = <T extends { connection: string; file?: FolderFile }>(all: T[] | undefined) =>
    (all ?? []).filter((c) => runsOn(c, connection));
  return {
    charts: mine(useQuery({ ...chartsQuery, enabled }).data?.charts),
    dashboards: mine(useQuery({ ...dashboardsQuery, enabled }).data?.dashboards),
  };
}

/**
 * ChartList is the sidebar's dashboards and charts of this connection: the ones saved, and the ones not, which an
 * AI client makes while the customer watches. Both are polled.
 */
export function ChartList() {
  const { connection, store } = useWorkspace();
  const { charts, dashboards } = useConnectionCharts();
  const folder = useFolder() !== undefined;
  const badge = (kept: { saved: boolean; file?: FolderFile }): Badge | undefined =>
    !kept.saved
      ? { text: "unsaved" }
      : kept.file
        ? stateBadge(kept.file)
        : folder
          ? { text: "config" }
          : undefined;
  const drawnDashboards = filed(
    "dashboards",
    dashboards,
    (d) => ({
      id: d.id,
      title: d.title,
      hint: d.file?.path,
      href: dashboardHref(connection.id, d.id),
      icon: dashboardIcon,
      badge: badge(d),
      open: () => store.openDashboard(d.id, d.title),
    }),
    folder,
  );
  const drawnCharts = filed(
    "charts",
    charts,
    (c) => ({
      id: c.id,
      title: c.title,
      hint: c.file?.path,
      href: chartHref(connection.id, c.id),
      icon: chartIconOf(c),
      badge: badge(c),
      open: () => store.openChart(c.id, c.title),
    }),
    folder,
  );
  return (
    <>
      <SideList label="Dashboards" items={drawnDashboards.top} groups={drawnDashboards.groups} />
      <SideList label="Charts" items={drawnCharts.top} groups={drawnCharts.groups} />
    </>
  );
}
