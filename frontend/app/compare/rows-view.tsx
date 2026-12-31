import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useInfiniteQuery } from "@tanstack/react-query";
import { Fragment, useId, useMemo, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { ViewSwitch, type ViewChoice } from "~/components/view-switch";
import type { DataDifference, DataTable } from "~/gen/dbselect/v1/data_compare_pb";
import { countOf, formatCount } from "~/lib/text";
import { running } from "~/tools/lifecycle";
import { comparedColumns, pairName } from "./data-plan";
import { isLong, keyPlaces, keyText, PAGE, shownPlaces, valuesOf, valueText } from "./data-rows";
import {
  countOfKind,
  KINDS,
  pickOf,
  rowChecked,
  toggleRow,
  unsyncable,
  type Kind,
} from "./data-selection";
import { rowsKey, type DataCompare, type DataState } from "./data-store";
import { kindMarks, markIcon } from "./mark";
import { RowValue } from "./row-value";

const views: Record<Kind, ViewChoice<Kind>> = {
  insert: { view: "insert", label: "Inserts", icon: markIcon(kindMarks.insert) },
  update: { view: "update", label: "Updates", icon: markIcon(kindMarks.update) },
  delete: { view: "delete", label: "Deletes", icon: markIcon(kindMarks.delete) },
};

/** says is what a kind's rows are, and what a sync does with one. */
const says: Record<Kind, string> = {
  insert: "Rows only the source has: a sync inserts them into the target.",
  update: "Rows both sides have that differ: a sync writes the source's values over the target's.",
  delete: "Rows only the target has: a sync deletes them from it.",
};

/**
 * Record is one row whole, a column to a tile: how a wide row is read where it cannot be read across. The key
 * comes first, then what differs, then the rest as the table has them.
 */
function Record({
  id,
  table,
  d,
  kind,
}: {
  id: string;
  table: DataTable;
  d: DataDifference;
  kind: Kind;
}) {
  const columns = comparedColumns(table);
  const key = keyPlaces(table);
  const changed = kind === "update" ? d.changed.filter((place) => !key.includes(place)) : [];
  const rest = columns.map((_, place) => place).filter((place) => !key.includes(place));
  const places = [...key, ...changed, ...rest.filter((place) => !changed.includes(place))];
  return (
    <dl id={id} className="row-record">
      {places.map((place) => (
        <div
          key={place}
          className="row-field"
          data-changed={changed.includes(place) ? "true" : undefined}
        >
          <dt>
            <span className="mono">{columns[place]!.target}</span>
            {key.includes(place) && <span className="chip chip-quiet">key</span>}
            {changed.includes(place) && <span className="chip chip-highlight">differs</span>}
          </dt>
          <dd className="mono">
            <RowValue d={d} kind={kind} place={place} long={isLong(d, kind, place)} />
          </dd>
        </div>
      ))}
    </dl>
  );
}

/**
 * RowsView are the rows of one table that differ, a kind at a time: each with its box, its key, and the columns
 * that differ, the target's value struck before the source's. A row opens to all of its columns.
 */
export function RowsView({
  id,
  store,
  state,
  place,
}: {
  id: string;
  store: DataCompare;
  state: DataState;
  /** place is the table's in the compare. */
  place: number;
}) {
  const base = useId();
  const { run, selection } = state;
  const table = run.tables[place]!;
  const result = run.results[place];
  const name = pairName(table);
  const kinds = KINDS.filter((k) => countOfKind(result, k) > 0);
  const asked = state.rows[place];
  const kind = asked !== undefined && kinds.includes(asked) ? asked : (kinds[0] ?? "update");
  const count = countOfKind(result, kind);
  const [every, setEvery] = useState(false);
  const [opened, setOpened] = useState<readonly string[]>([]);
  const { compareId } = run;
  const rows = useInfiniteQuery({
    queryKey: rowsKey(compareId, place, kind),
    queryFn: ({ pageParam, signal }) => store.page(place, kind, PAGE, pageParam, signal),
    initialPageParam: "",
    getNextPageParam: (last) => last.nextPageToken || undefined,
    staleTime: Infinity,
    refetchOnWindowFocus: false,
    retry: false,
  });
  const differences = useMemo(
    () => rows.data?.pages.flatMap((page) => page.differences) ?? [],
    [rows.data],
  );
  const columns = comparedColumns(table);
  const places = shownPlaces(table, kind, differences, every);
  const key = keyPlaces(table);
  const pick = pickOf(selection, place)[kind];
  const off = unsyncable(table, kind) !== "";
  // The server keeps the first rows of each kind, fewer where they are long.
  const listed = rows.data?.pages[0]?.listed ?? count;
  const left = listed - differences.length;
  const kindLabel = views[kind].label.toLowerCase();

  return (
    <div id={id} className="rows enter" role="group" aria-label={`Rows of ${name}`}>
      <div className="rows-head">
        <ViewSwitch
          label={`Rows of ${name} shown`}
          view={kind}
          views={kinds.map((k) => views[k])}
          onChange={(next) => store.set({ rows: { ...state.rows, [place]: next } })}
        />
        {kind === "update" && (
          <wa-switch
            size="s"
            checked={every}
            onInput={(e) => setEvery((e.target as WaSwitch).checked)}
          >
            All columns
          </wa-switch>
        )}
        <span className="rows-says">{says[kind]}</span>
      </div>
      {count > listed && (
        <p className="rows-note">
          <span className="chip chip-highlight">first {formatCount(listed)}</span>
          <span>
            Only the first {formatCount(listed)} of {formatCount(count)} {kindLabel} are listed. The
            rest are{" "}
            {pick.all
              ? `written with them while ${views[kind].label} is checked for ${name}.`
              : `not written unless ${views[kind].label} is checked for ${name}.`}
          </span>
        </p>
      )}
      {rows.isPending ? (
        <Busy>Reading the rows…</Busy>
      ) : rows.error && differences.length === 0 ? (
        <ErrorCallout
          title="The rows could not be read"
          error={rows.error}
          onRetry={() => void rows.refetch()}
          retrying={rows.isFetching}
        />
      ) : (
        <>
          <div className="data-table-scroll rows-scroll">
            <table className="data-table rows-table" data-kind={kind}>
              <caption className="wa-visually-hidden">
                {views[kind].label} of {name}
              </caption>
              <thead>
                <tr>
                  <th scope="col" className="rows-key">
                    {table.key.join(", ")}
                  </th>
                  {places.map((p) => (
                    <th key={p} scope="col">
                      {columns[p]!.target}
                    </th>
                  ))}
                  <th className="rows-rest" aria-hidden="true"></th>
                </tr>
              </thead>
              <tbody>
                {differences.map((d) => {
                  const named = keyText(table, d, kind);
                  const values = valuesOf(d, kind);
                  const open = opened.includes(d.id);
                  const record = `${base}-${d.id}`;
                  const checked = !off && rowChecked(pick, d.id);
                  return (
                    <Fragment key={d.id}>
                      <tr data-off={checked ? undefined : "true"}>
                        <th scope="row" className="rows-key">
                          <span className="rows-key-cell">
                            <wa-checkbox
                              size="s"
                              checked={checked}
                              disabled={off || running(state.sync)}
                              onInput={() =>
                                store.check(toggleRow(selection, place, kind, d.id, count))
                              }
                            >
                              <span className="wa-visually-hidden">{named}</span>
                              <span className="mono" aria-hidden="true">
                                {key.map((p) => valueText(values[p])).join(", ")}
                              </span>
                            </wa-checkbox>
                            <wa-button
                              size="xs"
                              appearance="plain"
                              aria-expanded={open}
                              aria-controls={open ? record : undefined}
                              onClick={() =>
                                setOpened(
                                  open ? opened.filter((o) => o !== d.id) : [...opened, d.id],
                                )
                              }
                            >
                              <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
                              <span className="wa-visually-hidden">Whole row {named}</span>
                            </wa-button>
                          </span>
                        </th>
                        {places.map((p) => (
                          <td
                            key={p}
                            className="mono"
                            data-changed={d.changed.includes(p) ? "true" : undefined}
                          >
                            <RowValue d={d} kind={kind} place={p} />
                          </td>
                        ))}
                        <td className="rows-rest" aria-hidden="true"></td>
                      </tr>
                      {open && (
                        <tr className="rows-whole">
                          <td colSpan={places.length + 2}>
                            <Record id={record} table={table} d={d} kind={kind} />
                          </td>
                        </tr>
                      )}
                    </Fragment>
                  );
                })}
              </tbody>
            </table>
          </div>
          <div className="rows-foot">
            <span role="status">
              {formatCount(differences.length)} of {countOf(count, kind)} shown
            </span>
            {left > 0 && (
              <wa-button
                size="s"
                appearance="outlined"
                loading={rows.isFetchingNextPage}
                onClick={() => void rows.fetchNextPage()}
              >
                Show {formatCount(Math.min(PAGE, left))} more
              </wa-button>
            )}
            {rows.error && <span className="rows-failed">The next rows could not be read.</span>}
          </div>
        </>
      )}
    </div>
  );
}
