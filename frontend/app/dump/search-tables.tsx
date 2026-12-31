import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useState } from "react";
import { Link } from "react-router";

import { Busy } from "~/components/feedback";
import { SearchField } from "~/files/search-field";
import type { Dump } from "~/gen/dbselect/v1/dump_pb";
import { countOf, formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { isAwaited, percentOf, waitingFor } from "./model";
import { useDumpSearch } from "./search";

/** SearchTables looks for a text in every column of every table, and lists the tables that hold it as they are found. */
export function SearchTables({ dump }: { dump: Dump }) {
  const { connection } = useWorkspace();
  const [state, search] = useDumpSearch(connection.id);
  const [text, setText] = useState(state.text);
  const wanted = text.trim();
  const start = () => {
    if (wanted !== "") {
      void search.start(wanted);
    }
  };
  const holding = state.tables.filter((t) => t.rows > 0);
  const failed = state.tables.filter((t) => t.error !== "");
  const without = state.tables.length - holding.length - failed.length;
  const asked = dump.tables.find((t) => t.name === state.asked);
  const several = new Set(dump.tables.map((t) => t.schema)).size > 1;
  return (
    <div className="dump-search">
      <form
        className="dump-search-form"
        role="search"
        aria-label="Search every table"
        onSubmit={(e) => {
          e.preventDefault();
          start();
        }}
      >
        <SearchField
          label="Search every table"
          value={text}
          disabled={dump.changed !== ""}
          onType={setText}
          onSearch={start}
        />
        {state.running ? (
          <wa-button key="cancel" size="s" appearance="outlined" onClick={search.cancel}>
            Cancel
          </wa-button>
        ) : (
          <wa-button
            key="search"
            size="s"
            appearance="outlined"
            disabled={wanted === "" || dump.changed !== ""}
            onClick={start}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faMagnifyingGlass} />
            </span>
            Search
          </wa-button>
        )}
      </form>
      {state.text === "" ? (
        <p className="stage-note">
          Every column of every table, one table after another. Capitals and small letters are the
          same.
        </p>
      ) : (
        <>
          {holding.length > 0 && (
            <ul className="dump-found" aria-label={`Tables that hold ${state.text}`}>
              {holding.map((t) => (
                <li key={`${t.schema}.${t.name}`}>
                  <Link
                    to={`/c/${connection.id}/t/${encodeURIComponent(t.schema)}/${encodeURIComponent(t.name)}`}
                    state={{ search: state.text }}
                    className="mono"
                  >
                    {several ? `${t.schema}.${t.name}` : t.name}
                  </Link>
                  <span>{countOf(t.rows, "row")}</span>
                </li>
              ))}
            </ul>
          )}
          {failed.map((t) => (
            <p key={`${t.schema}.${t.name}`} className="field-error dump-unsearched">
              <span className="mono">{t.name}</span> not searched: {t.error}
            </p>
          ))}
          {state.running ? (
            <Busy>
              {asked && isAwaited(dump, asked)
                ? waitingFor(dump, [asked.name])
                : asked
                  ? `Searching ${asked.name}…`
                  : `Waiting for the next table to be read… ${percentOf(dump)}% of the file`}
            </Busy>
          ) : (
            <p className="stage-note" role="status">
              {state.cancelled && "Cancelled before every table was searched. "}
              {holding.length === 0
                ? `No row of ${countOf(without, "table")} searched holds “${state.text}”.`
                : `${countOf(holding.length, "table holds", "tables hold")} “${state.text}”${without > 0 ? `, and ${formatCount(without)} ${without === 1 ? "does" : "do"} not` : ""}.`}
            </p>
          )}
        </>
      )}
    </div>
  );
}
