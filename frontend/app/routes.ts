import { type RouteConfig, index, route } from "@react-router/dev/routes";

import { docsRoutes } from "../../docs/routes.mts";

export default [
  index("routes/home.tsx"),
  route("connect", "routes/connect.tsx"),
  route("connect/import", "routes/connection-import.tsx"),
  route("connect/new", "routes/connection-new.tsx"),
  route("connect/edit/:name", "routes/connection-edit.tsx"),
  route("settings", "routes/settings.tsx", [
    index("routes/settings-general.tsx"),
    route("snippets", "routes/settings-snippets.tsx"),
    route("mcp", "routes/settings-mcp.tsx"),
    route("folder", "routes/settings-folder.tsx"),
    route("reporting", "routes/settings-reporting.tsx"),
    route("transfer", "routes/settings-transfer.tsx"),
  ]),
  route("c/:connectionId", "routes/workspace.tsx", [
    index("routes/workspace-index.tsx"),
    route("q/:tabId", "routes/query.tsx"),
    route("t/:schema/:name", "routes/table.tsx"),
    route("s/:schema/:name", "routes/sequence.tsx"),
    route("r/:schema/:routine", "routes/routine.tsx"),
    route("dump", "routes/dump.tsx"),
    route("activity", "routes/activity.tsx"),
    route("jobs", "routes/jobs.tsx"),
    route("index-report", "routes/index-report.tsx"),
    route("er/:schema", "routes/diagram.tsx"),
    route("uses/:kind/:schema/:name/:routineId?", "routes/dependencies.tsx"),
    route("compare", "routes/compare.tsx"),
    route("convert", "routes/convert.tsx"),
    route("test-data/:schema", "routes/test-data.tsx"),
    route("chart/:chartId", "routes/chart.tsx"),
    route("dashboard/:dashboardId", "routes/dashboard.tsx"),
  ]),
  route("compare", "routes/compare-files.tsx"),
  route("charts/:chartId", "routes/chart-link.tsx"),
  docsRoutes("routes/docs.tsx", "../../docs"),
  route("favicon.svg", "routes/favicon.ts"),
] satisfies RouteConfig;
