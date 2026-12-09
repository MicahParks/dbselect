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
import { chartsQuery } from "~/lib/charts";
import { dashboardsQuery } from "~/lib/dashboards";
import { useWorkspace } from "./context";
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
  const mine = <T extends { connection: string }>(all: T[] | undefined) =>
    (all ?? []).filter((c) => c.connection === connection.savedName);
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
  return (
    <>
      <SideList
        label="Dashboards"
        items={dashboards.map((d) => ({
          id: d.id,
          title: d.title,
          href: dashboardHref(connection.id, d.id),
          icon: dashboardIcon,
          badge: d.saved ? undefined : "unsaved",
          open: () => store.openDashboard(d.id, d.title),
        }))}
      />
      <SideList
        label="Charts"
        items={charts.map((c) => ({
          id: c.id,
          title: c.title,
          href: chartHref(connection.id, c.id),
          icon: chartIconOf(c),
          badge: c.saved ? undefined : "unsaved",
          open: () => store.openChart(c.id, c.title),
        }))}
      />
    </>
  );
}
