import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faArrowDown } from "@fortawesome/sharp-solid-svg-icons/faArrowDown";
import { faArrowUp } from "@fortawesome/sharp-solid-svg-icons/faArrowUp";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { faHeartPulse } from "@fortawesome/sharp-solid-svg-icons/faHeartPulse";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { faPause } from "@fortawesome/sharp-solid-svg-icons/faPause";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { CellViewer, movedCell, type ViewerCell } from "~/grid/cell-viewer";
import { client } from "~/lib/api";
import { can } from "~/lib/engine";
import { typed } from "~/lib/events";
import { countOf, formatCount } from "~/lib/text";
import {
  chainsOf,
  compareSessions,
  inTransaction,
  QUERY_COLUMN,
  sessionOf,
  VIEWER_COLUMNS,
  viewerRow,
  type Chain,
  type Session,
  type Signal,
  type Sort,
  type SortKey,
} from "~/workspace/activity";
import { useWorkspace } from "~/workspace/context";
import { SessionRow } from "~/workspace/session-row";
import { SignalDialog } from "~/workspace/signal-dialog";

/** SHOWN is the most sessions drawn at once: past it the filter narrows them. */
const SHOWN = 300;

const REFRESH = 5000;

/** MARKED is how long a row a waiter's link brought into view stays marked. */
const MARKED = 4000;

export default function ActivityTab() {
  const { connection, store } = useWorkspace();
  useEffect(() => {
    store.openActivity();
  }, [store]);

  const [auto, setAuto] = useState(true);
  const [activeOnly, setActiveOnly] = useState(false);
  const [needle, setNeedle] = useState("");
  const [sort, setSort] = useState<Sort>({ key: "state", down: false });
  const [all, setAll] = useState(false);
  const [asked, setAsked] = useState<Signal | null>(null);
  const [viewer, setViewer] = useState<ViewerCell | null>(null);
  const [byHand, setByHand] = useState(false);
  const [marked, setMarked] = useState<{ key: string; at: number } | null>(null);
  const activity = useQuery({
    queryKey: ["activity", connection.id],
    queryFn: () => client.listActivity({ connectionId: connection.id }),
    refetchInterval: auto ? REFRESH : false,
  });
  const refresh = () => {
    setByHand(true);
    void activity.refetch().finally(() => setByHand(false));
  };
  const signal = useMutation({
    mutationFn: ({ session, terminate }: Signal) =>
      client.cancelBackend({
        connectionId: connection.id,
        pid: session.pid,
        serial: session.serial,
        queryId: session.queryId,
        stateChangeTime: session.stateChange,
        terminate,
      }),
    onSuccess: (_, { session, terminate }) => {
      setAsked(null);
      notify(
        terminate
          ? `Terminated session ${session.name}`
          : `Cancelled the query of ${session.queryId ? "" : "session "}${session.name}`,
      );
      void activity.refetch();
    },
  });
  const ask = (session: Session, terminate: boolean) => {
    signal.reset();
    setAsked({ session, terminate });
  };
  // SQL Server ends a session but cannot cancel its statement alone; ClickHouse cancels a query and ends no session.
  const cancels = can(connection, Capability.CANCEL_QUERY);
  const terminates = can(connection, Capability.TERMINATE_SESSION);

  const { data, dataUpdatedAt } = activity;
  const sessions = useMemo(() => {
    // The sessions' times are on the server's clock, which may not be this machine's.
    const readAt = data?.readTime ? timestampDate(data.readTime).getTime() : dataUpdatedAt;
    return (data?.backends ?? []).map((b) => sessionOf(b, readAt));
  }, [data, dataUpdatedAt]);
  // The lock waits, on an engine that lists them: which session waits for which.
  const waits = can(connection, Capability.LOCK_WAITS);
  const chains = useMemo(
    () => (waits ? chainsOf(sessions) : new Map<string, Chain>()),
    [waits, sessions],
  );
  const active = sessions.filter((s) => s.state === "active" && s.client).length;
  const holding = sessions.filter(inTransaction).length;
  const blocked = waits ? sessions.filter((s) => s.blockedBy.length > 0).length : 0;
  const found = useMemo(() => {
    const words = needle.trim().toLowerCase();
    return (
      sessions
        // A session others wait for is kept beside them, running or not: it is what they wait on.
        .filter((s) => !activeOnly || s.state === "active" || chains.has(s.key))
        .filter(
          (s) =>
            words === "" ||
            [s.name, s.database, s.user, s.application, s.address, s.kind, s.state, s.wait, s.query]
              .join("\n")
              .toLowerCase()
              .includes(words),
        )
        .sort((a, b) => compareSessions(a, b, sort, chains))
    );
  }, [sessions, activeOnly, needle, sort, chains]);
  const shown = all ? found : found.slice(0, SHOWN);
  const rows = useMemo(() => shown.map(viewerRow), [shown]);
  // A holder the filter or the first 300 leave out is brought back before its row is marked.
  const show = (holder: Session) => {
    const at = found.findIndex((s) => s.key === holder.key);
    if (at === -1) setNeedle("");
    if (at === -1 || at >= SHOWN) setAll(true);
    setMarked({ key: holder.key, at: Date.now() });
  };
  useEffect(() => {
    if (!marked) return;
    const fade = setTimeout(() => setMarked(null), MARKED);
    return () => clearTimeout(fade);
  }, [marked]);

  useCommands((): Command[] => [
    {
      id: "activity:refresh",
      group: "Server activity",
      label: "Refresh",
      icon: faArrowsRotate,
      keywords: "reload activity processes",
      run: refresh,
    },
    {
      id: "activity:auto",
      group: "Server activity",
      label: auto ? "Pause auto-refresh" : "Resume auto-refresh",
      icon: auto ? faPause : faPlay,
      run: () => setAuto(!auto),
    },
    {
      id: "activity:active",
      group: "Server activity",
      label: activeOnly ? "Show every session" : "Show active sessions only",
      icon: faHeartPulse,
      run: () => setActiveOnly(!activeOnly),
    },
  ]);

  const tools: ToolbarItem[] = [
    {
      id: "filter",
      grow: true,
      basis: 9,
      slot: (
        <wa-input
          className="label-hidden"
          label="Filter the sessions"
          placeholder="Filter by user, database, application, or query…"
          size="s"
          type="search"
          with-clear
          value={needle}
          onInput={(e) => setNeedle(typed(e))}
        >
          <span slot="start">
            <FontAwesomeIcon icon={faMagnifyingGlass} />
          </span>
        </wa-input>
      ),
    },
    {
      id: "active",
      slot: (
        <wa-switch
          size="s"
          checked={activeOnly}
          onInput={(e) => setActiveOnly((e.target as WaSwitch).checked)}
        >
          Active only
        </wa-switch>
      ),
    },
    {
      id: "auto",
      label: auto ? "Pause auto-refresh" : "Resume auto-refresh",
      icon: auto ? faPause : faPlay,
      keep: 1,
      why: auto
        ? "The sessions are read again every 5 seconds"
        : "The sessions are read only when you press Refresh",
      onSelect: () => setAuto(!auto),
    },
    {
      id: "refresh",
      label: "Refresh",
      icon: faArrowsRotate,
      place: "pinned",
      iconOnly: true,
      loading: byHand,
      why: "Read the sessions again now",
      onSelect: refresh,
    },
  ];

  const sorter = (key: SortKey, label: string, downFirst = false) => (
    <div
      role="columnheader"
      className={`session-cell session-${key}`}
      aria-sort={sort.key === key ? (sort.down ? "descending" : "ascending") : "none"}
    >
      <button
        type="button"
        className="session-sort"
        onClick={() =>
          setSort(sort.key === key ? { key, down: !sort.down } : { key, down: downFirst })
        }
      >
        {label}
        {sort.key === key && <FontAwesomeIcon icon={sort.down ? faArrowDown : faArrowUp} />}
      </button>
    </div>
  );

  return (
    <div className="tab-pane activity-tab">
      <div className="pane-head">
        <FontAwesomeIcon icon={faHeartPulse} className="pane-icon" />
        <h1 className="pane-title pane-title-fixed">Server activity</h1>
        {data && (
          <span className={active > 0 ? "chip chip-brand" : "chip"}>
            {active > 0 && <span className="live-dot" aria-hidden="true"></span>}
            {formatCount(active)} running
          </span>
        )}
        {holding > 0 && (
          <span className="chip chip-warning" title="Sessions idle with a transaction open">
            {formatCount(holding)} in transaction
          </span>
        )}
        {blocked > 0 && (
          <span
            className="chip chip-danger"
            title="Sessions waiting for a lock another session holds"
          >
            {formatCount(blocked)} blocked
          </span>
        )}
        {!auto && <span className="chip chip-highlight">paused</span>}
        <div className="pane-facts">
          {data && <span>{countOf(sessions.length, "session")}</span>}
          {data && (
            <span>
              {auto ? "live, " : ""}read {new Date(dataUpdatedAt).toLocaleTimeString()}
            </span>
          )}
        </div>
      </div>
      <Toolbar
        label="Server activity"
        items={tools}
        end={
          data && found.length !== sessions.length ? (
            <span>
              {formatCount(found.length)} of {formatCount(sessions.length)}
            </span>
          ) : undefined
        }
      />
      {activity.error && (
        <div className="pane-alert">
          <ErrorCallout
            title="The server's activity could not be read"
            error={activity.error}
            onRetry={refresh}
            retrying={activity.isFetching}
          />
        </div>
      )}
      {activity.isPending ? (
        <div className="sessions-wait" data-busy="true">
          <Busy>Reading the server's sessions…</Busy>
          {Array.from({ length: 6 }, (_, i) => (
            <wa-skeleton key={i} effect="sheen"></wa-skeleton>
          ))}
        </div>
      ) : found.length === 0 && data ? (
        <div className="pane-state">
          {needle.trim() !== "" ? (
            <EmptyState
              icon={faMagnifyingGlass}
              title={`No session matches “${needle.trim()}”`}
              actions={
                <wa-button appearance="outlined" onClick={() => setNeedle("")}>
                  Clear the filter
                </wa-button>
              }
            />
          ) : (
            <EmptyState
              icon={faCircleCheck}
              title="Nothing is running"
              actions={
                activeOnly ? (
                  <wa-button appearance="outlined" onClick={() => setActiveOnly(false)}>
                    Show all {countOf(sessions.length, "session")}
                  </wa-button>
                ) : undefined
              }
            >
              {activeOnly
                ? "No session is running a statement right now."
                : "The server lists no session."}
            </EmptyState>
          )}
        </div>
      ) : (
        data && (
          <div className="sessions-scroll">
            <div
              className="sessions"
              role="table"
              aria-label="Server activity"
              aria-rowcount={found.length + 1}
            >
              <div role="rowgroup" className="sessions-head">
                <div role="row" className="session">
                  {sorter("state", "State")}
                  {sorter("ran", "Running for", true)}
                  {sorter("name", "ID")}
                  {sorter("who", "Session")}
                  <div role="columnheader" className="session-cell session-query">
                    Query
                  </div>
                  <div role="columnheader" className="session-cell session-actions">
                    <span className="wa-visually-hidden">Stop</span>
                  </div>
                </div>
              </div>
              <div role="rowgroup" className="sessions-body">
                {shown.map((s, i) => (
                  <SessionRow
                    key={s.key}
                    session={s}
                    chain={chains.get(s.key)}
                    marked={marked?.key === s.key ? marked.at : 0}
                    cancels={cancels}
                    terminates={terminates}
                    onAsk={ask}
                    onShow={show}
                    onView={() =>
                      setViewer({ columns: VIEWER_COLUMNS, rows, rowIndex: i, col: QUERY_COLUMN })
                    }
                  />
                ))}
              </div>
            </div>
            {found.length > shown.length && (
              <p className="sessions-more">
                The first {formatCount(shown.length)} of {formatCount(found.length)} sessions are
                shown: filter to narrow them, or{" "}
                <wa-button size="s" appearance="outlined" onClick={() => setAll(true)}>
                  Show all
                </wa-button>
              </p>
            )}
          </div>
        )
      )}
      <CellViewer
        cell={viewer}
        onClose={() => setViewer(null)}
        onMove={(dr, dc) => setViewer((v) => (v ? movedCell(v, dr, dc) : v))}
      />
      <SignalDialog
        asked={asked}
        pending={signal.isPending}
        error={signal.error}
        onSignal={(a) => signal.mutate(a)}
        onClose={() => setAsked(null)}
        onRefresh={refresh}
      />
    </div>
  );
}
