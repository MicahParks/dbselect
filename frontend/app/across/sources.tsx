import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import "@awesome.me/webawesome-pro/dist/components/tree-item/tree-item.js";
import type WaTreeItem from "@awesome.me/webawesome-pro/dist/components/tree-item/tree-item.js";
import "@awesome.me/webawesome-pro/dist/components/tree/tree.js";
import { faArrowRotateRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRotateRight";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { useMatch, useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import type { AcrossSource } from "~/gen/dbselect/v1/across_pb";
import { engineName } from "~/lib/engine";
import { typed } from "~/lib/events";
import { markOf } from "~/lib/mark";
import { catalogQuery } from "~/lib/session";
import { Branch } from "~/workspace/catalog";
import { relationIcons } from "~/workspace/kind-icons";
import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";
import { unquoted, written } from "./model";
import { refreshSources, useColors, useLetters, useListed, useSources } from "./open";
import { useOpenSource } from "./open-sources";
import { writeName } from "./written";

/** SourceName is a connection as the sidebar names it: its color, its engine, its name in SQL, and as it is saved. */
function SourceName({ source }: { source: AcrossSource }) {
  const colorOf = useColors();
  const lettersOf = useLetters();
  return (
    <span className="across-source">
      <span className="mark-swatch" aria-hidden="true" {...markOf(colorOf(source))}></span>
      <span className="engine-mark across-source-engine" title={engineName(source.engine)}>
        {lettersOf(source)}
      </span>
      <span className="across-source-names">
        <span className="mono across-source-sql truncate">{source.sqlName}</span>
        {unquoted(source.sqlName) !== source.name && (
          <span className="across-source-saved truncate">{source.name}</span>
        )}
      </span>
    </span>
  );
}

/**
 * Sources is the sidebar of a query across connections: the open connections by the names a statement gives them,
 * each with its tables, which a click or a drag writes into the statement; the saved ones that one click opens;
 * and those it cannot read, with why.
 */
export function Sources() {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const inQuery = useMatch("/c/:connectionId/q/:tabId") !== null;
  const sources = useSources();
  const catalog = useQuery(catalogQuery(connection.id, false));
  const listed = useListed(connection.id);
  const [filter, setFilter] = useState("");
  const needle = filter.trim().toLowerCase();
  const shown = useMemo(
    () =>
      listed
        .map((l) => ({
          ...l,
          relations: needle
            ? l.relations.filter(
                (r) =>
                  r.name.toLowerCase().includes(needle) ||
                  l.source.sqlName.toLowerCase().includes(needle),
              )
            : l.relations,
        }))
        .filter((l) => !needle || l.relations.length > 0),
    [listed, needle],
  );
  const all = sources.data ?? [];
  const closed = all.filter((s) => s.connectionId === "" && s.unreadable === "");
  const unreadable = all.filter((s) => s.unreadable !== "");
  const reasons = [...new Set(unreadable.map((s) => s.unreadable))];
  const opener = useOpenSource();
  const refresh = () => void refreshSources(connection.id);

  const write = (name: string) => {
    if (inQuery) {
      writeName(name);
    } else {
      const tab = store.newQueryTab(`SELECT *\nFROM ${name}\nLIMIT 100`);
      void navigate(tabHref(connection.id, tab));
    }
  };
  const onSelect = (event: Event) => {
    const item = (event as CustomEvent<{ selection: WaTreeItem[] }>).detail.selection[0];
    const name = item?.dataset.written;
    if (item && name) {
      // The pick is an act, not a place: the same table can be written again.
      item.selected = false;
      write(name);
    }
  };

  return (
    <>
      <div className="sidebar-tools">
        <wa-input
          className="catalog-filter label-hidden"
          size="s"
          label="Filter tables"
          placeholder="Filter tables…"
          type="search"
          value={filter}
          onInput={(e) => setFilter(typed(e))}
          with-clear
        >
          <span slot="start">
            <FontAwesomeIcon icon={faMagnifyingGlass} />
          </span>
        </wa-input>
        <wa-button
          id="across-refresh"
          size="s"
          appearance="plain"
          loading={sources.isFetching || catalog.isFetching}
          onClick={refresh}
        >
          <FontAwesomeIcon icon={faArrowRotateRight} />
          <span className="wa-visually-hidden">Read the connections again</span>
        </wa-button>
        <wa-tooltip for="across-refresh">Read the connections again</wa-tooltip>
      </div>
      <div className="sidebar-scroll">
        <nav className="catalog across-sources" aria-label="Connections">
          {sources.isPending && (
            <p className="across-sources-note">
              <Busy timed={false}>Reading the connections</Busy>
            </p>
          )}
          {sources.isError && (
            <ErrorCallout
              title="The connections could not be listed"
              error={sources.error}
              onRetry={refresh}
            />
          )}
          {sources.data && (
            <>
              <h2 className="eyebrow across-sources-title">Open</h2>
              {shown.length === 0 ? (
                <p className="across-sources-note text-quiet">
                  {needle
                    ? "No table matches."
                    : "No open connection can be read. Open one below, or from the connection list."}
                </p>
              ) : (
                <wa-tree
                  selection="leaf"
                  onwa-selection-change={onSelect}
                  style={{ "--indent-guide-width": "1px" }}
                >
                  {shown.map(({ source, relations }) => (
                    <Branch
                      key={source.connectionId}
                      label={<SourceName source={source} />}
                      count={relations.length}
                      expanded={needle !== "" || shown.length === 1 || relations.length <= 12}
                      empty={relations.length === 0}
                    >
                      {relations.map((relation) => {
                        const name = written(source.sqlName, relation.name);
                        return (
                          <wa-tree-item
                            key={relation.name}
                            data-written={name}
                            title={`Write ${name}`}
                          >
                            <span
                              className="across-table"
                              draggable
                              onDragStart={(event) => {
                                event.dataTransfer.setData("text/plain", name);
                                event.dataTransfer.effectAllowed = "copy";
                              }}
                            >
                              <FontAwesomeIcon
                                icon={relationIcons[relation.kind]}
                                className="catalog-icon"
                                fixedWidth
                              />
                              <span className="catalog-item truncate">{relation.name}</span>
                            </span>
                          </wa-tree-item>
                        );
                      })}
                    </Branch>
                  ))}
                </wa-tree>
              )}
              {shown.length > 0 && !needle && (
                <p className="across-sources-note text-quiet">
                  Click a table, or drag it into the statement, to write its name.
                </p>
              )}
              {closed.length > 0 && !needle && (
                <>
                  <h2 className="eyebrow across-sources-title">Saved, not open</h2>
                  <ul className="across-sources-list">
                    {closed.map((source) => (
                      <li key={source.name}>
                        <SourceName source={source} />
                        <wa-button
                          size="xs"
                          appearance="outlined"
                          loading={opener.opening === source.name}
                          disabled={opener.opening !== undefined && opener.opening !== source.name}
                          onClick={() => opener.open(source.name)}
                        >
                          Open
                          <span className="wa-visually-hidden"> {source.name}</span>
                        </wa-button>
                      </li>
                    ))}
                  </ul>
                  {opener.failed && (
                    <p className="across-sources-note across-open-failed" role="alert">
                      {opener.failed.name} did not open:{" "}
                      <span className="mono">{opener.failed.message}</span>
                    </p>
                  )}
                </>
              )}
              {unreadable.length > 0 && !needle && (
                <>
                  <h2 className="eyebrow across-sources-title">Can't be read</h2>
                  <ul className="across-sources-list across-sources-unreadable">
                    {unreadable.map((source) => (
                      <li key={`${source.connectionId}:${source.name}`}>
                        <SourceName source={source} />
                      </li>
                    ))}
                  </ul>
                  {reasons.map((reason) => (
                    <p key={reason} className="across-sources-note text-quiet">
                      {reason.charAt(0).toUpperCase() + reason.slice(1)}.
                    </p>
                  ))}
                </>
              )}
            </>
          )}
        </nav>
      </div>
      {opener.dialog}
    </>
  );
}
