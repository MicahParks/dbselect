import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faGrid2Plus } from "@fortawesome/sharp-solid-svg-icons/faGrid2Plus";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { useMutation, useQuery } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";
import { useNavigate } from "react-router";

import { drawn } from "~/chart/saved-tab";
import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import type { Tool } from "~/components/toolbar";
import type { Chart } from "~/gen/dbselect/v1/chart_pb";
import type { Dashboard } from "~/gen/dbselect/v1/dashboard_pb";
import { dashboardClient, errorMessage } from "~/lib/api";
import { autofocus } from "~/lib/autofocus";
import { refreshCharts } from "~/lib/charts";
import { dashboardsQuery, refreshDashboards } from "~/lib/dashboards";
import { own, typed } from "~/lib/events";
import { runsOn, useFolderReady } from "~/lib/folder";
import { useWorkspace } from "~/workspace/context";
import { defaultPlace } from "~/workspace/place";
import { tabHref } from "~/workspace/store";
import { added, tilesOf } from "./layout";

/**
 * useAddToDashboard puts a chart on one of its connection's dashboards, or on a new one, which is saved. A saved
 * dashboard saves the chart too. It answers the toolbar's tool, whose choices are the dashboards, the dialog that
 * names a new one, and a way to open that dialog from elsewhere.
 */
export function useAddToDashboard(chart: Chart): {
  tool: Tool;
  dialog: ReactNode;
  startNew: () => void;
} {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const [naming, setNaming] = useState(false);
  const [title, setTitle] = useState("");
  const folderReady = useFolderReady();
  // A saved dashboard holds what is kept where it is, and the unsaved charts it takes along.
  const dashboards = (useQuery(dashboardsQuery).data?.dashboards ?? []).filter(
    (d) =>
      runsOn(d, connection) &&
      drawn(d.file, true) &&
      (!d.saved || !chart.saved || (d.file === undefined) === (chart.file === undefined)),
  );
  /** follow gives the chart's tab the id it has once it became a file with the dashboard. */
  const follow = async (d: Dashboard | undefined) => {
    const now = d?.tiles.at(-1)?.chartId;
    if (now !== undefined && now !== chart.id) {
      const tab = store.moved("chart", chart.id, now, chart.title);
      await Promise.all([refreshDashboards(), refreshCharts()]);
      return tab;
    }
    await Promise.all([refreshDashboards(), refreshCharts(chart.id)]);
    return undefined;
  };
  const holds = (d: Dashboard) => d.tiles.some((t) => t.chartId === chart.id);

  const add = useMutation({
    mutationFn: (d: Dashboard) =>
      dashboardClient.updateDashboard({
        dashboard: {
          id: d.id,
          title: d.title,
          connection: d.connection,
          tiles: added(tilesOf(d.tiles), chart.id),
          refresh: d.refresh,
          saved: d.saved,
          file: d.file,
        },
      }),
    onSuccess: async ({ dashboard }, d) => {
      const tab = await follow(dashboard);
      if (tab) {
        await navigate(tabHref(connection.id, tab), { replace: true });
      }
      notify(
        d.saved && !chart.saved
          ? `Added to ${d.title}, and saved the chart with it`
          : `Added to ${d.title}`,
      );
    },
    onError: (error) => notify(`The chart was not added: ${errorMessage(error)}`, "danger", 6000),
  });
  const make = useMutation({
    mutationFn: async () =>
      dashboardClient.createDashboard({
        place: await defaultPlace(connection, folderReady && (!chart.saved || !!chart.file)),
        dashboard: {
          title: title.trim(),
          connection: chart.connection,
          tiles: [{ chartId: chart.id }],
          saved: true,
        },
      }),
    onSuccess: async ({ dashboard }) => {
      setNaming(false);
      await follow(dashboard);
      if (dashboard) {
        notify(`Saved ${dashboard.title}`);
        await navigate(tabHref(connection.id, store.openDashboard(dashboard.id, dashboard.title)));
      }
    },
  });
  const submit = () => {
    if (title.trim() !== "" && !make.isPending) {
      make.mutate();
    }
  };
  const startNew = () => {
    make.reset();
    setTitle("");
    setNaming(true);
  };

  const tool: Tool = {
    id: "dashboard",
    label: "Add to dashboard",
    icon: faGrid2Plus,
    loading: add.isPending,
    why: "Put this chart on a dashboard of its connection",
    choices: [
      { id: "new", label: "New dashboard…", icon: faPlus, onSelect: startNew },
      ...dashboards.map((d) => ({
        id: d.id,
        label: d.title,
        hint: holds(d) ? "on it" : d.saved ? undefined : "unsaved",
        disabled: holds(d),
        onSelect: () => add.mutate(d),
      })),
    ],
  };
  const dialog = (
    <wa-dialog
      label="New dashboard"
      open={naming}
      light-dismiss
      onwa-after-hide={own(() => setNaming(false))}
    >
      <form
        className="wa-stack wa-gap-m"
        onSubmit={(event) => {
          event.preventDefault();
          submit();
        }}
      >
        <wa-input ref={autofocus} label="Title" value={title} onInput={(e) => setTitle(typed(e))}>
          <span slot="hint">
            Saved in dbSelect's config file, under {chart.connection}, with this chart on it
            {chart.saved ? "." : ", which is saved with it."}
          </span>
        </wa-input>
        {make.error && <ErrorCallout title="The dashboard was not saved" error={make.error} />}
      </form>
      <wa-button slot="footer" appearance="plain" onClick={() => setNaming(false)}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        disabled={title.trim() === ""}
        loading={make.isPending}
        onClick={submit}
      >
        Save
      </wa-button>
    </wa-dialog>
  );
  return { tool, dialog, startNew };
}
