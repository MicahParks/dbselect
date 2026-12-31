import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/drawer/drawer.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/relative-time/relative-time.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faArrowUpRightFromSquare } from "@fortawesome/sharp-solid-svg-icons/faArrowUpRightFromSquare";
import { faClockRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faClockRotateLeft";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId, useState } from "react";

import { EmptyState } from "~/components/feedback";
import { autofocus } from "~/lib/autofocus";
import { own, typed } from "~/lib/events";
import { countOf, formatDuration } from "~/lib/text";
import { clearHistory, useHistory } from "./history";

export function HistoryDrawer({
  identity,
  open,
  onClose,
  onPick,
  onOpen,
}: {
  identity: string;
  open: boolean;
  onClose: () => void;
  onPick: (sql: string) => void;
  onOpen: (sql: string) => void;
}) {
  const uid = useId();
  const entries = useHistory(identity);
  const [filter, setFilter] = useState("");
  const [clearing, setClearing] = useState(false);
  const needle = filter.trim().toLowerCase();
  const shown = needle ? entries.filter((e) => e.sql.toLowerCase().includes(needle)) : entries;

  return (
    <wa-drawer
      className="history-drawer"
      label="Query history"
      placement="end"
      light-dismiss
      open={open}
      onwa-after-hide={own(() => {
        setFilter("");
        setClearing(false);
        onClose();
      })}
    >
      <div className="history">
        {entries.length > 0 && (
          <div className="history-find">
            <wa-input
              ref={autofocus}
              size="s"
              type="search"
              className="label-hidden"
              label="Search history"
              placeholder="Search history…"
              with-clear
              value={filter}
              onInput={(e) => setFilter(typed(e))}
              onKeyDown={(e) => {
                if (e.key === "Enter" && shown[0]) {
                  e.preventDefault();
                  onPick(shown[0].sql);
                }
              }}
            >
              <FontAwesomeIcon slot="start" icon={faMagnifyingGlass} />
            </wa-input>
            <p className="eyebrow">
              {needle
                ? `${shown.length} of ${countOf(entries.length, "statement")}`
                : `${countOf(entries.length, "statement")}, newest first`}
              {shown.length > 0 && needle ? " · Enter takes the first" : ""}
            </p>
          </div>
        )}
        {entries.length === 0 && (
          <EmptyState icon={faClockRotateLeft} title="The history is empty">
            Each statement you run on this database is kept here, on this machine: the latest 200,
            with when it ran, how long it took, and whether it worked.
          </EmptyState>
        )}
        {entries.length > 0 && shown.length === 0 && (
          <EmptyState
            icon={faMagnifyingGlass}
            title="Nothing matches"
            actions={
              <wa-button size="s" appearance="outlined" onClick={() => setFilter("")}>
                Clear the search
              </wa-button>
            }
          >
            No statement in the history holds <span className="mono">{filter.trim()}</span>.
          </EmptyState>
        )}
        <ul className="history-list stagger">
          {shown.map((entry) => (
            <li key={entry.at} className="history-item">
              <button type="button" className="history-entry" onClick={() => onPick(entry.sql)}>
                <pre className="history-sql">{entry.sql}</pre>
                <span className="history-meta">
                  {!entry.ok && <span className="chip chip-danger">failed</span>}
                  {entry.on !== undefined && (
                    <span className="chip chip-quiet">on {countOf(entry.on, "database")}</span>
                  )}
                  <wa-relative-time
                    date={new Date(entry.at).toISOString()}
                    title={new Date(entry.at).toLocaleString()}
                    sync
                  ></wa-relative-time>
                  <span className="mono">{formatDuration(entry.durationMs)}</span>
                </span>
              </button>
              <wa-button
                id={`${uid}${entry.at}`}
                className="history-open"
                size="s"
                appearance="plain"
                onClick={() => onOpen(entry.sql)}
              >
                <FontAwesomeIcon icon={faArrowUpRightFromSquare} />
                <span className="wa-visually-hidden">Open in a new query tab</span>
              </wa-button>
              <wa-tooltip for={`${uid}${entry.at}`}>Open in a new query tab</wa-tooltip>
            </li>
          ))}
        </ul>
      </div>
      {clearing ? (
        <>
          <span slot="footer" className="history-ask">
            Forget {entries.length === 1 ? "this statement" : `all ${entries.length} statements`}?
          </span>
          <wa-button slot="footer" appearance="plain" size="s" onClick={() => setClearing(false)}>
            Keep
          </wa-button>
          <wa-button
            slot="footer"
            variant="danger"
            size="s"
            onClick={() => {
              clearHistory(identity);
              setClearing(false);
            }}
          >
            Clear history
          </wa-button>
        </>
      ) : (
        <wa-button
          slot="footer"
          appearance="plain"
          variant="danger"
          size="s"
          disabled={entries.length === 0}
          onClick={() => setClearing(true)}
        >
          Clear history
        </wa-button>
      )}
    </wa-drawer>
  );
}
