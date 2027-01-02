import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faCalendarClock } from "@fortawesome/sharp-solid-svg-icons/faCalendarClock";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faCodeCompare } from "@fortawesome/sharp-solid-svg-icons/faCodeCompare";
import { faChartNetwork } from "@fortawesome/sharp-solid-svg-icons/faChartNetwork";
import { faDiagramProject } from "@fortawesome/sharp-solid-svg-icons/faDiagramProject";
import { faFlaskVial } from "@fortawesome/sharp-solid-svg-icons/faFlaskVial";
import { faFileZipper } from "@fortawesome/sharp-solid-svg-icons/faFileZipper";
import { faHeartPulse } from "@fortawesome/sharp-solid-svg-icons/faHeartPulse";
import { faListOl } from "@fortawesome/sharp-solid-svg-icons/faListOl";
import { faMagnifyingGlassChart } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassChart";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faRightLongToLine } from "@fortawesome/sharp-solid-svg-icons/faRightLongToLine";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { Link, useLocation, useNavigate } from "react-router";

import { wordOf } from "~/files/kinds";
import { forgetTab, syncingIn } from "~/compare/data-store";
import { ConvertMark } from "~/convert/mark";
import { convertingIn, forgetConversion } from "~/convert/store";
import { ConfirmDialog } from "~/components/confirm-dialog";
import { notify } from "~/components/toast";
import { NotUnderstoodCount } from "~/dump/status";
import { ChartType } from "~/gen/dbselect/v1/chart_pb";
import { TransactionState } from "~/gen/dbselect/v1/result_pb";
import { selectedValue } from "~/lib/events";
import { savedQueriesQuery } from "~/lib/saved-queries";
import { countOf } from "~/lib/text";
import { stagedCount } from "~/diagram/design";
import { changesLabel, tableId, useChangedTables } from "~/table/store";
import { TestDataMark } from "~/test-data/mark";
import { readRecipe, yours } from "~/test-data/model";
import { fillingIn, forgetTestData } from "~/test-data/store";
import { debuggingTab, debugs, stoppedSays, useDebugging } from "~/debug/store";
import { DebugMark } from "~/debug/tab-mark";
import { catalogQuery } from "~/lib/session";
import { closeConsole, isOpen, useTransactions } from "./consoles";
import { chartIcons, dashboardIcon } from "./chart-list";
import { useWorkspace } from "./context";
import { tabIcon } from "./kind-icons";
import { hrefAfter, type Tab, tabHref, tabShown, tabTitle as titleOf, useTabs } from "./store";
import { tabPlace } from "./tab-place";

const icons = {
  query: faTerminal,
  sequence: faListOl,
  dump: faFileZipper,
  activity: faHeartPulse,
  jobs: faCalendarClock,
  "index-report": faMagnifyingGlassChart,
  diagram: faDiagramProject,
  dependencies: faChartNetwork,
  compare: faCodeCompare,
  convert: faRightLongToLine,
  "test-data": faFlaskVial,
  chart: chartIcons[ChartType.UNSPECIFIED],
  dashboard: dashboardIcon,
};

export function TabStrip() {
  const { connection, design, store, pending, structure } = useWorkspace();
  const tabTitle = (tab: Tab) =>
    tab.kind === "dump" ? `This ${wordOf(connection)}` : titleOf(tab);
  const tabs = useTabs(store);
  // Read so the strip is drawn again when either changes.
  useChangedTables(pending);
  useChangedTables(structure);
  const designed = useSyncExternalStore(design.subscribe, () =>
    tabs
      .filter((tab) => tab.kind === "diagram" && stagedCount(design.design(tab.schema).staged) > 0)
      .map((tab) => tab.id)
      .join(" "),
  ).split(" ");
  const transactions = useTransactions(connection.id);
  const schemas = useQuery(catalogQuery(connection.id, false)).data?.schemas;
  const iconOf = (tab: Tab) =>
    tab.kind === "table" || tab.kind === "routine" ? tabIcon(tab, schemas) : icons[tab.kind];
  // The strip is drawn again as a debugger starts or ends, so what a close asks is true of it.
  useDebugging(connection.id);
  const navigate = useNavigate();
  const location = useLocation();
  const [closing, setClosing] = useState<Tab | null>(null);
  const savedSql = new Map(
    useQuery(savedQueriesQuery).data?.savedQueries.map((q) => [q.id, q.sql]) ?? [],
  );
  // A tab linked to a saved query is marked while its text is not what Save last kept, or what its file last held
  // while the folder is missing.
  const edited = (tab: Tab) => {
    if (unsavedSource(tab)) {
      return true;
    }
    if (tab.kind !== "query" || tab.savedId === undefined) {
      return false;
    }
    const kept = savedSql.get(tab.savedId) ?? tab.base;
    return kept !== undefined && kept !== tab.sql;
  };

  const pendingOf = (tab: Tab) => {
    if (tab.kind !== "table" && tab.kind !== "sequence") {
      return 0;
    }
    const table = tableId(tab.schema, tab.name);
    return pending.count(table) + structure.count(table);
  };

  const drop = (tab: Tab) => {
    const next = store.close(tab.id);
    if (tab.kind === "query") {
      closeConsole(connection.id, tab.id);
    }
    if (tab.kind === "compare") {
      forgetTab(connection.id, tab.id);
    }
    if (tab.kind === "convert") {
      forgetConversion(connection.id, tab.id);
    }
    if (tab.kind === "test-data") {
      forgetTestData(connection.id, tab.id);
    }
    if (tab.kind === "routine") {
      void debugs.close(tabPlace(connection.id, tab.id));
    }
    return next;
  };
  const visit = (tab: Tab | undefined) =>
    void navigate(hrefAfter(connection.id, tab), { replace: true });
  const closeNow = (tab: Tab) => {
    const active = tabShown(connection.id, tab, location);
    const next = drop(tab);
    if (active) {
      visit(next);
    }
  };
  const shown = tabs.find((tab) => tabShown(connection.id, tab, location));
  // A compare's sync is one transaction, which closing its tab stops.
  const syncs = (tab: Tab) =>
    (tab.kind === "compare" && syncingIn(connection.id, tab.id)) ||
    (tab.kind === "convert" && convertingIn(connection.id, tab.id)) ||
    (tab.kind === "test-data" && fillingIn(connection.id, tab.id));
  const holds = (tab: Tab) =>
    pendingOf(tab) > 0 ||
    isOpen(transactions.get(tab.id)) ||
    syncs(tab) ||
    unsavedSource(tab) ||
    debuggingTab(connection.id, tab.id) !== undefined ||
    planned(tab) > 0;
  const stopping = closing ? debuggingTab(connection.id, closing.id) : undefined;
  const close = (tab: Tab) => {
    if (holds(tab)) {
      setClosing(tab);
    } else {
      closeNow(tab);
    }
  };
  // Closing many at once never asks and never loses work: a tab that holds some stays, and is counted.
  const closeMany = (keep: (tab: Tab) => boolean) => {
    const going = tabs.filter((tab) => !keep(tab));
    const kept = going.filter(holds);
    for (const tab of going) {
      if (!holds(tab)) {
        drop(tab);
      }
    }
    const left = store.snapshot();
    if (!shown || !left.includes(shown)) {
      visit(left[0]);
    }
    if (kept.length > 0) {
      notify(
        `${kept.length === 1 ? "1 tab stays" : `${kept.length} tabs stay`}: pending changes, unsaved source, a plan changed by hand, an open transaction, or a sync under way.`,
        "warning",
        5000,
      );
    }
  };

  // The tab shown is kept in sight, and a wheel moves the strip sideways.
  const strip = useRef<HTMLDivElement>(null);
  useEffect(() => {
    strip.current
      ?.querySelector(".tab-link.active")
      ?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [shown?.id, tabs.length]);
  useEffect(() => {
    const el = strip.current;
    if (!el) {
      return;
    }
    const onWheel = (event: WheelEvent) => {
      if (event.deltaY !== 0 && event.deltaX === 0 && el.scrollWidth > el.clientWidth) {
        event.preventDefault();
        el.scrollLeft += event.deltaY;
      }
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, []);

  return (
    <nav className="tabstrip" aria-label="Open tabs">
      <div ref={strip} className="tabstrip-scroll">
        {tabs.map((tab) => (
          <div
            key={tab.id}
            className="tab"
            onAuxClick={(e) => {
              if (e.button === 1) {
                e.preventDefault();
                close(tab);
              }
            }}
          >
            <Link
              to={tabHref(connection.id, tab)}
              className={tab === shown ? "tab-link active" : "tab-link"}
              aria-current={tab === shown ? "page" : undefined}
            >
              <FontAwesomeIcon icon={iconOf(tab)} className="tab-icon" fixedWidth />
              <span className="tab-title truncate">{tabTitle(tab)}</span>
              {pendingOf(tab) > 0 && (
                <span className="tab-pending">
                  <span className="wa-visually-hidden">{changesLabel(pendingOf(tab))}</span>
                </span>
              )}
              {/* What a diagram stages stays when its tab is closed, so nothing asks. */}
              {designed.includes(tab.id) && (
                <span className="tab-pending">
                  <span className="wa-visually-hidden">Pending changes</span>
                </span>
              )}
              {edited(tab) && (
                <span className="tab-pending">
                  <span className="wa-visually-hidden">Unsaved changes</span>
                </span>
              )}
              {isOpen(transactions.get(tab.id)) && (
                <TransactionMark failed={transactions.get(tab.id) === TransactionState.FAILED} />
              )}
              {tab.kind === "routine" && <DebugMark connectionId={connection.id} tabId={tab.id} />}
              {tab.kind === "dump" && <NotUnderstoodCount />}
              {tab.kind === "convert" && (
                <ConvertMark connectionId={connection.id} tabId={tab.id} />
              )}
              {tab.kind === "test-data" && (
                <TestDataMark connectionId={connection.id} tabId={tab.id} />
              )}
            </Link>
            <button
              type="button"
              className="tab-close"
              aria-label={`Close ${tabTitle(tab)}`}
              onClick={() => close(tab)}
            >
              <FontAwesomeIcon icon={faXmark} />
            </button>
          </div>
        ))}
      </div>
      <wa-button
        id="new-query-tab"
        appearance="plain"
        size="s"
        className="tabstrip-new"
        onClick={() => void navigate(tabHref(connection.id, store.newQueryTab()))}
      >
        <FontAwesomeIcon icon={faPlus} />
        <span className="wa-visually-hidden">New query</span>
      </wa-button>
      <wa-tooltip for="new-query-tab">New query tab</wa-tooltip>
      {tabs.length > 1 && (
        <wa-dropdown
          className="tabstrip-all"
          placement="bottom-end"
          onwa-select={(e) => {
            const value = selectedValue(e);
            if (value === "close-others") {
              closeMany((tab) => tab === shown);
            } else if (value === "close-all") {
              closeMany(() => false);
            } else {
              const tab = store.tab(value);
              if (tab) {
                void navigate(tabHref(connection.id, tab));
              }
            }
          }}
        >
          <wa-button slot="trigger" id="all-tabs" appearance="plain" size="s">
            <FontAwesomeIcon icon={faChevronDown} />
            <span className="wa-visually-hidden">All tabs</span>
          </wa-button>
          <span className="eyebrow menu-label">{tabs.length} open tabs</span>
          {tabs.map((tab) => (
            <wa-dropdown-item key={tab.id} value={tab.id} type="checkbox" checked={tab === shown}>
              <FontAwesomeIcon slot="icon" icon={iconOf(tab)} fixedWidth />
              {tabTitle(tab)}
            </wa-dropdown-item>
          ))}
          <wa-divider></wa-divider>
          <wa-dropdown-item value="close-others" disabled={!shown}>
            Close the other tabs
          </wa-dropdown-item>
          <wa-dropdown-item value="close-all">Close every tab</wa-dropdown-item>
        </wa-dropdown>
      )}
      <ConfirmDialog
        open={closing !== null && closing.kind !== "test-data"}
        title={closing ? `Close ${tabTitle(closing)}` : "Close"}
        confirmLabel={
          closing?.kind === "query"
            ? "Roll back and close"
            : closing?.kind === "compare"
              ? "Stop the sync and close"
              : closing?.kind === "convert"
                ? "Stop and close"
                : stopping
                  ? "Stop and close"
                  : closing?.kind === "routine"
                    ? "Discard edits"
                    : "Discard and close"
        }
        onConfirm={() => {
          if (closing?.kind === "table" || closing?.kind === "sequence") {
            pending.discard(tableId(closing.schema, closing.name));
            structure.discard(tableId(closing.schema, closing.name));
          }
          if (closing) {
            closeNow(closing);
          }
          setClosing(null);
        }}
        onCancel={() => setClosing(null)}
      >
        <p style={{ margin: 0 }}>
          {closing?.kind === "query"
            ? "This tab's open transaction will be rolled back: what it changed is not kept."
            : closing?.kind === "compare"
              ? "This compare is writing rows to its target. Closing the tab stops the sync: it is one transaction, rolled back unless it has ended."
              : closing?.kind === "convert"
                ? "Closing the tab stops the conversion. Finished tables stay in the target. The table being copied is dropped."
                : stopping
                  ? stoppedSays(stopping)
                  : closing?.kind === "routine"
                    ? "What you typed over its source is not saved, and will be lost. The routine in the database is not changed."
                    : `${closing ? changesLabel(pendingOf(closing)) : "Pending changes"} of this ${closing?.kind === "sequence" ? "sequence" : "table"} will be lost. The database is not changed.`}
        </p>
      </ConfirmDialog>
      <CloseTestData
        tab={closing?.kind === "test-data" ? closing : undefined}
        filling={closing !== null && syncs(closing)}
        onClose={() => {
          if (closing) {
            closeNow(closing);
          }
          setClosing(null);
        }}
        onKeep={() => setClosing(null)}
      />
    </nav>
  );
}

/** planned counts the columns of a test data tab's plan that were changed by hand. */
function planned(tab: Tab): number {
  return tab.kind === "test-data" ? yours(readRecipe(tab.recipe)) : 0;
}

/** CloseTestData asks before a test data tab is closed: over the fill it stops, else over the changes it loses. */
function CloseTestData({
  tab,
  filling,
  onClose,
  onKeep,
}: {
  tab: Tab | undefined;
  filling: boolean;
  onClose: () => void;
  onKeep: () => void;
}) {
  const changes = tab ? planned(tab) : 0;
  return (
    <ConfirmDialog
      open={tab !== undefined}
      title={filling ? "Stop the fill?" : "Close this plan?"}
      confirmLabel={filling ? "Stop and close" : "Close and lose them"}
      cancelLabel={filling ? "Keep filling" : "Keep it open"}
      onConfirm={onClose}
      onCancel={onKeep}
    >
      <p style={{ margin: 0 }}>
        {filling
          ? "Nothing is kept: every table goes back to as it was."
          : `Its ${countOf(changes, "changed column")} and its seed are kept only in this tab.`}
      </p>
    </ConfirmDialog>
  );
}

/** unsavedSource is a routine's tab with source typed and not saved. */
function unsavedSource(tab: Tab): boolean {
  return tab.kind === "routine" && (tab.source !== undefined || tab.body !== undefined);
}

function TransactionMark({ failed }: { failed: boolean }) {
  return (
    <span className={failed ? "tab-pending failed" : "tab-pending"}>
      <span className="wa-visually-hidden">
        {failed ? "Transaction failed" : "Transaction open"}
      </span>
    </span>
  );
}
