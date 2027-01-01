import { faBookmark } from "@fortawesome/sharp-solid-svg-icons/faBookmark";
import { faDatabase } from "@fortawesome/sharp-solid-svg-icons/faDatabase";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useState } from "react";

import { isAcross } from "~/across/model";
import { Sources } from "~/across/sources";
import { TabPanel, Tabs } from "~/components/tabs";
import { FolderStatus } from "~/gen/dbselect/v1/folder_pb";
import { useFolder } from "~/lib/folder";
import { persist, persisted } from "~/lib/persist";
import { Catalog } from "./catalog";
import { useWorkspace } from "./context";
import { ChartList, useConnectionCharts } from "./chart-list";
import { QueryList, useOfferedQueries } from "./query-list";

type View = "database" | "saved";

const VIEW_KEY = "dbselect.sidebarView";

function storedView(): View {
  return persisted(VIEW_KEY) === "saved" ? "saved" : "database";
}

/**
 * Sidebar is what a connection has to open, in two views: Database, its catalog, and Saved, what the customer
 * and their AI clients keep for it, the saved queries, dashboards, and charts. Each view has the sidebar's whole
 * height, and the one not shown stays drawn, so its place is kept.
 */
export function Sidebar() {
  const [view, setView] = useState<View>(storedView);
  const choose = (next: View) => {
    setView(next);
    persist(VIEW_KEY, next);
  };
  // A query across connections has no database of its own: its first view is the connections it reads.
  const across = isAcross(useWorkspace().connection);
  const queries = useOfferedQueries();
  const { charts, dashboards } = useConnectionCharts();
  const missing = useFolder()?.status === FolderStatus.MISSING;
  const kept = queries.length + charts.length + dashboards.length;
  return (
    <>
      <Tabs
        label="Sidebar"
        base="sidebar"
        className="sidebar-views"
        active={view}
        onChange={choose}
        tabs={[
          across
            ? { name: "database", label: "Connections", icon: faPlug }
            : { name: "database", label: "Database", icon: faDatabase },
          { name: "saved", label: "Saved", icon: faBookmark, count: kept > 0 ? kept : undefined },
        ]}
      />
      <TabPanel
        base="sidebar"
        name="database"
        active={view === "database"}
        className="sidebar-view"
      >
        {across ? <Sources /> : <Catalog />}
      </TabPanel>
      <TabPanel base="sidebar" name="saved" active={view === "saved"} className="sidebar-view">
        <div className="sidebar-scroll">
          <QueryList />
          <ChartList />
          {kept === 0 && !missing && (
            <div className="sidebar-empty">
              <FontAwesomeIcon icon={faBookmark} />
              <p>
                <strong>Nothing saved yet.</strong>
              </p>
              <p>
                Save a query from its tab with <kbd>Ctrl</kbd> <kbd>S</kbd>. Draw any result as a
                chart and save it, or let an AI client make one: charts and dashboards collect here.
              </p>
            </div>
          )}
        </div>
      </TabPanel>
    </>
  );
}
