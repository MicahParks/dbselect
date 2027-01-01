import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faClock } from "@fortawesome/sharp-solid-svg-icons/faClock";
import { faFileCode } from "@fortawesome/sharp-solid-svg-icons/faFileCode";
import { faDownload } from "@fortawesome/sharp-solid-svg-icons/faDownload";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useIsFetching, useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router";

import { ClaimDialog } from "~/chart/claim";
import { drawn, GoneTab, TitleHead, UnreadFile } from "~/chart/saved-tab";
import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import {
  added,
  dashboardKey,
  moved,
  refreshMs,
  refreshText,
  refreshes,
  removed,
  resized,
  sameTiles,
  tilesOf,
  type TileSpec,
} from "~/dashboard/layout";
import { tileStateOf } from "~/dashboard/export";
import { ExportDashboard } from "~/dashboard/export-dialog";
import { Tile, type TileChange, type TileHandle } from "~/dashboard/tile";
import { TileState } from "~/gen/dbselect/v1/dashboard_service_pb";
import { FileState } from "~/gen/dbselect/v1/folder_pb";
import type { RunChartResponse } from "~/gen/dbselect/v1/chart_service_pb";
import type { Dashboard, DashboardRefresh } from "~/gen/dbselect/v1/dashboard_pb";
import { dashboardClient, queryClient } from "~/lib/api";
import { chartRunQuery, chartsQuery, refreshCharts } from "~/lib/charts";
import { useUnclaimed } from "~/lib/claims";
import { dashboardsQuery, refreshDashboards } from "~/lib/dashboards";
import { selectedValue } from "~/lib/events";
import {
  fileName,
  openedBefore,
  rememberOpened,
  rememberRan,
  runsOn,
  useFolderReady,
} from "~/lib/folder";
import { type Held, useHeld } from "~/lib/kept";
import { useSaveKey } from "~/lib/save-key";
import { countOf } from "~/lib/text";
import { chartIconOf, dashboardIcon } from "~/workspace/chart-list";
import { useWorkspace } from "~/workspace/context";
import { defaultPlace } from "~/workspace/place";
import { ChangedOnDisk, FileCallout, OverwriteDialog } from "~/workspace/query-file";
import { hrefAfter, tabHref } from "~/workspace/store";
import type { Route } from "./+types/dashboard";

export default function DashboardTab({ params }: Route.ComponentProps) {
  const { store } = useWorkspace();
  // The polled list, so a chart an AI client adds to an unsaved dashboard shows while it is open.
  const list = useQuery(dashboardsQuery);
  const dashboard = list.data?.dashboards.find((d) => d.id === params.dashboardId);
  useEffect(() => {
    if (dashboard) {
      store.openDashboard(dashboard.id, dashboard.title);
    }
  }, [store, dashboard]);

  if (list.isPending) {
    return (
      <div className="tab-pane" data-busy="true">
        <div className="pane-scroll">
          <div className="dashboard-grid" aria-hidden="true">
            {["wide", "small", "small", "small", "wide", "small"].map((size, i) => (
              <wa-skeleton key={i} effect="sheen" className="tile" data-size={size}></wa-skeleton>
            ))}
          </div>
          <span className="wa-visually-hidden" role="status">
            Opening the dashboard…
          </span>
        </div>
      </div>
    );
  }
  if (!dashboard) {
    return (
      <GoneTab
        noun="dashboard"
        error={list.error}
        retrying={list.isFetching}
        onRetry={() => void list.refetch()}
        close={() => store.closeDashboard(params.dashboardId)}
      >
        The dashboard is gone: it was deleted, or made before dbSelect last started and never saved.
      </GoneTab>
    );
  }
  if (dashboard.file && !drawn(dashboard.file, true)) {
    return (
      <UnreadFile
        noun="dashboard"
        file={dashboard.file}
        reading={list.isFetching}
        onRead={() => void list.refetch()}
      />
    );
  }
  return <HeldDashboard key={dashboard.id} dashboard={dashboard} />;
}

function HeldDashboard({ dashboard }: { dashboard: Dashboard }) {
  const page = useHeld(dashboard, dashboardKey);
  // A change on the server, a save or an AI client's chart, comes back as a new dashboard: the page starts over.
  return (
    <DashboardPage
      key={dashboardKey(page.held)}
      dashboard={page.held}
      latest={dashboard}
      page={page}
    />
  );
}

function DashboardPage({
  dashboard,
  latest,
  page,
}: {
  dashboard: Dashboard;
  /** latest is the dashboard as it is saved now, which for a file may not be what the page was opened on. */
  latest: Dashboard;
  page: Held<Dashboard>;
}) {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const [title, setTitle] = useState(dashboard.title);
  const [tiles, setTiles] = useState<TileSpec[]>(() => tilesOf(dashboard.tiles));
  const [refresh, setRefresh] = useState(dashboard.refresh);
  const [dragged, setDragged] = useState<number>();
  const [over, setOver] = useState<number>();
  // flashed is the chart whose tile was just moved or resized, marked until the next change.
  const [flashed, setFlashed] = useState<string>();
  const [deleting, setDeleting] = useState(false);
  const [exporting, setExporting] = useState(false);
  const handles = useRef(new Map<string, TileHandle>());
  const mine = runsOn(dashboard, connection);
  const owner = dashboard.file ? connection.savedName : dashboard.connection;
  const folderReady = useFolderReady();
  // Opening a dashboard runs its charts, once: a chart its file gains after that waits to be run.
  const [opened] = useState(() => dashboard.file !== undefined && openedBefore(dashboard.id));
  useEffect(() => {
    if (dashboard.file && mine) {
      rememberOpened(dashboard.id);
    }
  }, [dashboard, mine]);
  const charts = useQuery({ ...chartsQuery, enabled: mine });
  const chartOf = (id: string) => {
    if (!charts.data) {
      return undefined;
    }
    return charts.data.charts.find((c) => c.id === id) ?? null;
  };
  // A saved dashboard holds what is kept where it is, and the unsaved charts it takes along.
  const own = (charts.data?.charts ?? []).filter(
    (c) =>
      runsOn(c, connection) &&
      drawn(c.file, c.sql !== "") &&
      (!dashboard.saved || !c.saved || (c.file === undefined) === (dashboard.file === undefined)),
  );
  const unclaimed = useUnclaimed(
    tiles.flatMap((t) => chartOf(t.chartId) ?? []),
    connection.id,
  );
  const [claiming, setClaiming] = useState(false);
  const addable = own.filter((c) => !tiles.some((t) => t.chartId === c.id));
  const holdsUnsaved = tiles.some((t) => chartOf(t.chartId)?.saved === false);
  const changed =
    title.trim() !== dashboard.title ||
    refresh !== dashboard.refresh ||
    !sameTiles(tiles, tilesOf(dashboard.tiles));
  const { onEdited } = page;
  useEffect(() => onEdited(changed), [onEdited, changed]);
  const [asking, setAsking] = useState(false);
  // An unsaved dashboard of charts the config file keeps is kept with them.
  const intoFolder =
    !dashboard.saved &&
    folderReady &&
    !tiles.some(({ chartId }) => chartOf(chartId)?.saved && !chartOf(chartId)?.file);

  const ran = (key: readonly unknown[]) =>
    key[0] === "chartRun" && key[2] === connection.id && tiles.some((t) => t.chartId === key[1]);
  const running = useIsFetching({ predicate: (q) => ran(q.queryKey) }) > 0;
  const runAgain = () => void queryClient.refetchQueries({ predicate: (q) => ran(q.queryKey) });

  /** shownTiles is what each tile shows now, read from its run in the cache. */
  const shownTiles = () =>
    tiles.map(({ chartId }) => {
      const chart = chartOf(chartId);
      const { queryKey } = chartRunQuery(chart ?? { id: chartId, sql: "" }, connection.id);
      const run = queryClient.getQueryState<RunChartResponse>(queryKey);
      const state = tileStateOf(chart, { data: run?.data, error: run?.error });
      return { state, rows: state === TileState.READ ? (run?.data?.result?.rows.length ?? 0) : 0 };
    });
  /** exported draws the tiles in turn: each is a chart drawn twice, off screen. */
  const exported = async (signal: AbortSignal) => {
    const made = [];
    for (const { chartId } of tiles) {
      signal.throwIfAborted();
      const tile = handles.current.get(chartId);
      if (tile) {
        made.push(await tile.exported());
      }
    }
    return made;
  };

  const change = (index: number, c: TileChange) => {
    const id = tiles[index]?.chartId;
    if ("size" in c) {
      setTiles(resized(tiles, index, c.size));
      setFlashed(id);
    } else if ("move" in c) {
      setTiles(moved(tiles, index, index + c.move));
      setFlashed(id);
    } else {
      setTiles(removed(tiles, index));
    }
  };
  const add = (id: string) => {
    const chart = chartOf(id);
    if (chart) {
      rememberRan(chart);
    }
    setTiles(added(tiles, id));
    setFlashed(id);
  };

  const save = useMutation({
    mutationFn: async () =>
      dashboardClient.updateDashboard({
        place: await defaultPlace(connection, intoFolder),
        dashboard: {
          id: dashboard.id,
          title: title.trim(),
          connection: dashboard.connection,
          tiles,
          refresh,
          saved: true,
          file: latest.file,
        },
      }),
    onSuccess: async ({ dashboard: kept }) => {
      setAsking(false);
      notify(`Saved ${kept?.title ?? dashboard.title}`);
      // What became a file is known by its path.
      tiles.forEach(({ chartId }, i) => {
        const now = kept?.tiles[i]?.chartId;
        if (now !== undefined && now !== chartId) {
          store.moved("chart", chartId, now, chartOf(chartId)?.title ?? "");
        }
      });
      if (kept && kept.id !== dashboard.id) {
        const tab = store.moved("dashboard", dashboard.id, kept.id, kept.title);
        await Promise.all([refreshDashboards(), refreshCharts()]);
        if (tab) {
          await navigate(tabHref(connection.id, tab), { replace: true });
        }
        return;
      }
      await Promise.all([refreshDashboards(), refreshCharts()]);
      page.take();
    },
    onError: () => {
      setAsking(false);
      void refreshDashboards();
    },
  });
  const changedOnDisk = page.changed && !save.isPending;
  const remove = useMutation({
    mutationFn: () =>
      dashboardClient.deleteDashboard({ id: dashboard.id, revision: latest.file?.revision }),
    onSuccess: async () => {
      setDeleting(false);
      const next = store.closeDashboard(dashboard.id);
      await refreshDashboards();
      notify(`Deleted ${dashboard.title}`);
      await navigate(hrefAfter(connection.id, next), {
        replace: true,
      });
    },
  });
  const unsavable =
    title.trim() === ""
      ? "A dashboard needs a title"
      : dashboard.file?.state === FileState.NEWER
        ? "A newer dbSelect wrote this file. Saving it here could drop what this version does not know."
        : dashboard.saved && !changed
          ? "Nothing has changed since it was saved"
          : "";
  const saveNow = () => {
    if (unsavable !== "" || save.isPending) {
      return;
    }
    if (changedOnDisk) {
      setAsking(true);
    } else {
      save.mutate();
    }
  };
  useSaveKey(saveNow);
  const askDelete = () => {
    remove.reset();
    setDeleting(true);
  };
  const exportable = mine && tiles.length > 0;
  const newQuery = () => void navigate(tabHref(connection.id, store.newQueryTab()));

  useCommands((): Command[] => [
    {
      id: "dashboard:run",
      group: "This dashboard",
      label: "Run all",
      icon: faArrowsRotate,
      keywords: "refresh reload rerun",
      run: runAgain,
    },
    {
      id: "dashboard:save",
      group: "This dashboard",
      label: dashboard.saved ? "Save changes" : "Save dashboard",
      detail: "Ctrl S",
      icon: faFloppyDisk,
      run: saveNow,
    },
    ...addable.map((c) => ({
      id: `dashboard:add:${c.id}`,
      group: "Add to this dashboard",
      label: c.title,
      icon: chartIconOf(c),
      run: () => add(c.id),
    })),
    ...(unclaimed.length > 0
      ? [
          {
            id: "dashboard:claim",
            group: "This dashboard",
            label: "Say which charts' statements are yours…",
            icon: faFileCode,
            keywords: "ai client author login",
            run: () => setClaiming(true),
          },
        ]
      : []),
    ...(exportable
      ? [
          {
            id: "dashboard:export",
            group: "This dashboard",
            label: "Export this dashboard as HTML…",
            icon: faDownload,
            keywords: "send share download file",
            run: () => setExporting(true),
          },
        ]
      : []),
    {
      id: "dashboard:delete",
      group: "This dashboard",
      label: "Delete this dashboard…",
      icon: faTrash,
      run: askDelete,
    },
  ]);

  const addChoices =
    addable.length > 0
      ? addable.map((c) => ({
          id: c.id,
          label: c.title,
          icon: chartIconOf(c),
          hint: c.saved ? undefined : "unsaved",
          onSelect: () => add(c.id),
        }))
      : [
          {
            id: "none",
            label: `Every chart of ${owner} is on it`,
            disabled: true,
            onSelect: () => undefined,
          },
        ];
  const tools: ToolbarItem[] = [
    {
      id: "save",
      label: dashboard.saved ? "Save changes" : "Save dashboard",
      icon: faFloppyDisk,
      place: "pinned",
      variant: "brand",
      appearance: "accent",
      disabled: unsavable !== "",
      loading: save.isPending,
      why:
        unsavable ||
        (dashboard.file
          ? `Write the dashboard to ${fileName(dashboard.file.path)}`
          : `Keep the dashboard, and the unsaved charts it holds, in ${intoFolder ? "the folder" : "the config file"}`),
      hint: "Ctrl+S",
      onSelect: saveNow,
    },
    {
      id: "run",
      label: "Run again",
      icon: faArrowsRotate,
      keep: 3,
      disabled: !mine || tiles.length === 0,
      loading: running,
      why: "Run every chart's statement again",
      onSelect: runAgain,
    },
    {
      id: "add",
      label: "Add chart",
      icon: faPlus,
      keep: 2,
      disabled: !mine,
      why: "Put another of this connection's charts on the dashboard",
      choices: addChoices,
    },
    {
      id: "refresh",
      label: `Refresh ${refreshText[refresh].toLowerCase()}`,
      icon: faClock,
      keep: 1,
      why: "How often every chart runs again while this tab shows",
      choices: refreshes.map((r) => ({
        id: String(r),
        label: refreshText[r],
        checked: r === refresh,
        onSelect: () => setRefresh(r as DashboardRefresh),
      })),
    },
    {
      id: "export",
      label: "Export as HTML…",
      icon: faDownload,
      keep: 0,
      disabled: !exportable,
      why:
        mine && tiles.length === 0
          ? "Add a chart first"
          : "One file that opens in any browser, offline",
      onSelect: () => setExporting(true),
    },
    {
      id: "delete",
      label: "Delete",
      icon: faTrash,
      place: "more",
      variant: "danger",
      onSelect: askDelete,
    },
  ];

  return (
    <div className="tab-pane dashboard-tab">
      <div className="pane-head">
        <TitleHead
          icon={dashboardIcon}
          label="Dashboard title"
          title={title}
          saved={dashboard.saved}
          changed={changed}
          onTitle={setTitle}
        />
        <div className="pane-facts">
          <span>{countOf(tiles.length, "chart")}</span>
          <span>refresh {refreshText[refresh].toLowerCase()}</span>
        </div>
      </div>
      <Toolbar
        label="Dashboard"
        items={tools}
        end={running ? <Busy timed={false}>Running…</Busy> : undefined}
      />
      {!dashboard.saved && (
        <p className="pane-note pane-note-highlight">
          This dashboard is kept in memory and goes when dbSelect stops. Save it to keep it in the{" "}
          {intoFolder ? "folder" : "config file"}, with the unsaved charts it holds.
        </p>
      )}
      {dashboard.saved && holdsUnsaved && (
        <p className="pane-note pane-note-highlight">
          Saving keeps the unsaved charts it holds in the{" "}
          {dashboard.file ? "folder" : "config file"} too.
        </p>
      )}
      {changedOnDisk && dashboard.file && (
        <ChangedOnDisk path={dashboard.file.path} onKeep={page.keep} onTake={page.take} />
      )}
      {unclaimed.length > 0 && (
        <FileCallout
          variant="warning"
          actions={
            <wa-button size="s" appearance="outlined" onClick={() => setClaiming(true)}>
              {unclaimed.length === 1 ? "See its statement…" : "See their statements…"}
            </wa-button>
          }
        >
          {unclaimed.length === 1 ? "One chart here was" : `${unclaimed.length} charts here were`}{" "}
          saved before dbSelect noted who wrote a chart's statement, so{" "}
          {unclaimed.length === 1 ? "it waits, or shows" : "each waits, or shows"} only what the
          connection's AI login may read. Say{" "}
          {unclaimed.length === 1 ? "it's yours, and it runs" : "which are yours, and they run"} as
          your login.
        </FileCallout>
      )}
      {save.error && (
        <div className="pane-alert">
          <ErrorCallout
            title="The dashboard was not saved"
            error={save.error}
            onRetry={saveNow}
            retrying={save.isPending}
          />
        </div>
      )}
      {!mine ? (
        <div className="pane-state">
          <EmptyState
            icon={faPlug}
            title={
              dashboard.file
                ? "This dashboard is for other connections"
                : `This dashboard is ${dashboard.connection}'s`
            }
            actions={
              <wa-button
                appearance="outlined"
                onClick={() => void navigate("/connect", { viewTransition: true })}
              >
                All connections
              </wa-button>
            }
          >
            {dashboard.file
              ? "Its file names a kind of connection or a database that this one is not."
              : "Its charts run on the saved connection it was made on, which this tab's connection was not opened from. Open that connection to see it."}
          </EmptyState>
        </div>
      ) : tiles.length === 0 ? (
        <div className="pane-state">
          {own.length === 0 ? (
            <EmptyState
              icon={dashboardIcon}
              title="No chart is on this dashboard yet"
              actions={
                <wa-button appearance="outlined" onClick={newQuery}>
                  <span slot="start">
                    <FontAwesomeIcon icon={faTerminal} />
                  </span>
                  New query
                </wa-button>
              }
            >
              {owner} has no chart yet. Run a query, show its result as a chart, and save it: then
              add it here.
            </EmptyState>
          ) : (
            <EmptyState
              icon={dashboardIcon}
              title="No chart is on this dashboard yet"
              actions={
                <wa-dropdown onwa-select={(e) => add(selectedValue(e))}>
                  <wa-button slot="trigger" variant="brand" with-caret>
                    Choose a chart
                  </wa-button>
                  {addable.map((c) => (
                    <wa-dropdown-item key={c.id} value={c.id}>
                      <FontAwesomeIcon slot="icon" icon={chartIconOf(c)} fixedWidth />
                      {c.title}
                    </wa-dropdown-item>
                  ))}
                </wa-dropdown>
              }
            >
              Add one with Add chart, or from a chart's tab with Add to dashboard.
            </EmptyState>
          )}
        </div>
      ) : (
        <div className="pane-scroll dashboard-scroll">
          <div className="dashboard-grid stagger">
            {tiles.map((tile, index) => (
              <Tile
                key={tile.chartId}
                ref={(handle: TileHandle | null) => {
                  if (handle) {
                    handles.current.set(tile.chartId, handle);
                  } else {
                    handles.current.delete(tile.chartId);
                  }
                }}
                tile={tile}
                chart={chartOf(tile.chartId)}
                first={index === 0}
                last={index === tiles.length - 1}
                freshWaits={opened}
                refetchInterval={refreshMs(refresh)}
                dropping={over === index && dragged !== undefined && dragged !== index}
                dragging={dragged === index}
                flash={flashed === tile.chartId}
                onChange={(c) => change(index, c)}
                onClaim={() => setClaiming(true)}
                onDragStart={() => setDragged(index)}
                onDragOver={() => setOver(index)}
                onDrop={() => {
                  if (dragged !== undefined) {
                    setTiles(moved(tiles, dragged, index));
                    setFlashed(tiles[dragged]?.chartId);
                  }
                  setDragged(undefined);
                  setOver(undefined);
                }}
                onDragEnd={() => {
                  setDragged(undefined);
                  setOver(undefined);
                }}
              />
            ))}
          </div>
        </div>
      )}

      <ClaimDialog charts={unclaimed} open={claiming} onClose={() => setClaiming(false)} />
      {exporting && (
        <ExportDashboard
          title={title.trim() || dashboard.title}
          connection={owner}
          tiles={shownTiles()}
          exported={exported}
          onRun={runAgain}
          onClose={() => setExporting(false)}
        />
      )}
      <OverwriteDialog
        path={dashboard.file?.path ?? ""}
        open={asking}
        busy={save.isPending}
        onConfirm={() => save.mutate()}
        onCancel={() => setAsking(false)}
      />
      <ConfirmDialog
        open={deleting}
        title={`Delete ${dashboard.title}?`}
        confirmLabel="Delete"
        busy={remove.isPending}
        onConfirm={() => remove.mutate()}
        onCancel={() => setDeleting(false)}
      >
        <p style={{ margin: 0 }}>
          {dashboard.file ? (
            <>
              The file <span className="mono">{dashboard.file.path}</span> is deleted from the
              folder. Its charts stay.
            </>
          ) : dashboard.saved ? (
            "The dashboard leaves dbSelect's config file. Its charts stay."
          ) : (
            "The dashboard was never saved, and is gone for good. Its charts stay."
          )}
        </p>
        {remove.error && (
          <ErrorCallout title="The dashboard was not deleted" error={remove.error} />
        )}
      </ConfirmDialog>
    </div>
  );
}
