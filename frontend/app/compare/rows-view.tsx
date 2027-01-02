import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faBan } from "@fortawesome/sharp-solid-svg-icons/faBan";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faCopy } from "@fortawesome/sharp-solid-svg-icons/faCopy";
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
import {
  differs,
  isLong,
  keyPlaces,
  keyText,
  keyValue,
  PAGE,
  rowNumber,
  shownPlaces,
} from "./data-rows";
import {
  countOfKind,
  LISTED,
  pickOf,
  rowChecked,
  toggleRow,
  unsyncable,
  type Kind,
  type Listed,
} from "./data-selection";
import { rowsKey, type DataCompare, type DataState } from "./data-store";
import { AsideRows } from "./aside-rows";
import { type FileSides, sidesOf } from "./files";
import { kindMarks, markIcon } from "./mark";
import { RowValue } from "./row-value";

const views: Record<Listed, ViewChoice<Listed>> = {
  insert: { view: "insert", label: "Inserts", icon: markIcon(kindMarks.insert) },
  update: { view: "update", label: "Updates", icon: markIcon(kindMarks.update) },
  delete: { view: "delete", label: "Deletes", icon: markIcon(kindMarks.delete) },
  repeated: { view: "repeated", label: "Repeated keys", icon: faCopy },
  skipped: { view: "skipped", label: "Not compared", icon: faBan },
};

/** says is what a kind's rows are, and what a sync does with one. */
const says: Record<Listed, string> = {
  insert: "Rows only the source has: a sync inserts them into the target.",
  update: "Rows both sides have that differ: a sync writes the source's values over the target's.",
  delete: "Rows only the target has: a sync deletes them from it.",
  repeated:
    "These keys appear more than once on a side, so their rows can't be matched one to one. They are compared with nothing.",
  skipped:
    "Rows of the file the table could not hold as they are. The table's rows of the same keys are left alone.",
};

/** exportedSays is what a kind's rows are where the source's file was exported to be edited. */
const exportedSays: Partial<Record<Listed, string>> = {
  insert: "Rows added in the file: a sync inserts them into the table.",
  update: "Rows edited in the file: a sync writes the edited values, and no other.",
  delete: "Rows exported and taken out of the file since: a sync deletes them from the table.",
  skipped:
    "Rows of the file that a sync leaves alone, and the table's rows of the same keys with them.",
};

/** between are the kinds and what each is where two files are compared, and neither is written. */
function between(
  table: DataTable,
  files: FileSides,
): Record<Kind, { label: string; says: string }> {
  const { source, target } = sidesOf(table, files);
  const whole =
    table.key.length === 0 ? " Without a key a changed row shows once on each side." : "";
  return {
    insert: { label: `Only in ${source}`, says: `Rows ${target} does not have.${whole}` },
    update: {
      label: "Different",
      says: `Rows of one key that differ: the value of ${target} is struck, and that of ${source} follows it.`,
    },
    delete: { label: `Only in ${target}`, says: `Rows ${source} does not have.${whole}` },
  };
}

function isKind(listed: Listed): listed is Kind {
  return listed !== "repeated" && listed !== "skipped";
}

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
          data-changed={differs(d, kind, place) ? "true" : undefined}
        >
          <dt>
            <span className="mono">{columns[place]!.target}</span>
            {key.includes(place) && <span className="chip chip-quiet">key</span>}
            {differs(d, kind, place) && <span className="chip chip-highlight">differs</span>}
          </dt>
          <dd className="mono">
            <RowValue d={d} kind={kind} place={place} long={isLong(d, kind, place)} />
          </dd>
        </div>
      ))}
    </dl>
  );
}

/** RowsTable is the rows of one kind of a table, each with its box where the target is written. */
function RowsTable({
  store,
  state,
  place,
  kind,
  label,
  differences,
  every,
  files,
}: {
  store: DataCompare;
  state: DataState;
  place: number;
  kind: Kind;
  label: string;
  differences: readonly DataDifference[];
  every: boolean;
  files: FileSides;
}) {
  const base = useId();
  const [opened, setOpened] = useState<readonly string[]>([]);
  const { run, selection } = state;
  const table = run.tables[place]!;
  const result = run.results[place];
  const count = countOfKind(result, kind);
  const columns = comparedColumns(table);
  const places = shownPlaces(table, kind, differences, every);
  const key = keyPlaces(table);
  const whole = table.key.length === 0;
  const numbered = !whole && differences.some((d) => rowNumber(d) !== "");
  const pick = pickOf(selection, place)[kind];
  const off = unsyncable(table, kind, result) !== "";
  return (
    <div className="data-table-scroll rows-scroll">
      <table className="data-table rows-table" data-kind={files.target ? undefined : kind}>
        <caption className="wa-visually-hidden">{label}</caption>
        <thead>
          <tr>
            <th scope="col" className="rows-key">
              {whole ? "Row" : table.key.join(", ")}
            </th>
            {numbered && <th scope="col">Row</th>}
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
            const open = opened.includes(d.id);
            const record = `${base}-${d.id}`;
            const shown = whole
              ? rowNumber(d)
              : key.map((p, i) => (
                  <Fragment key={p}>
                    {i > 0 && ", "}
                    {differs(d, kind, p) ? (
                      <RowValue d={d} kind={kind} place={p} />
                    ) : (
                      keyValue(d, kind, p)
                    )}
                  </Fragment>
                ));
            const checked = !off && rowChecked(pick, d.id);
            return (
              <Fragment key={d.id}>
                <tr data-off={checked || files.target ? undefined : "true"}>
                  <th
                    scope="row"
                    className="rows-key"
                    data-changed={key.some((p) => differs(d, kind, p)) ? "true" : undefined}
                  >
                    <span className="rows-key-cell">
                      {files.target ? (
                        <span className="mono">{shown}</span>
                      ) : (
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
                            {shown}
                          </span>
                        </wa-checkbox>
                      )}
                      {d.times > 1n && (
                        <span className="chip chip-quiet">× {formatCount(d.times)}</span>
                      )}
                      <wa-button
                        size="xs"
                        appearance="plain"
                        aria-expanded={open}
                        aria-controls={open ? record : undefined}
                        onClick={() =>
                          setOpened(open ? opened.filter((o) => o !== d.id) : [...opened, d.id])
                        }
                      >
                        <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
                        <span className="wa-visually-hidden">Whole row {named}</span>
                      </wa-button>
                    </span>
                  </th>
                  {numbered && <td className="mono">{rowNumber(d)}</td>}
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
                    <td colSpan={places.length + (numbered ? 3 : 2)}>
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
  files,
}: {
  id: string;
  store: DataCompare;
  state: DataState;
  /** place is the table's in the compare. */
  place: number;
  files: FileSides;
}) {
  const { run, selection } = state;
  const table = run.tables[place]!;
  const result = run.results[place];
  const name = pairName(table);
  const kinds = LISTED.filter((k) => countOfKind(result, k) > 0);
  const asked = state.rows[place];
  const kind = asked !== undefined && kinds.includes(asked) ? asked : (kinds[0] ?? "update");
  const count = countOfKind(result, kind);
  const [every, setEvery] = useState(false);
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
  const pick = isKind(kind) ? pickOf(selection, place)[kind] : undefined;
  const found = files.target ? between(table, files) : undefined;
  const view = (k: Listed) =>
    found && isKind(k) ? { ...views[k], label: found[k].label } : views[k];
  // The server keeps the first rows of each kind, fewer where they are long.
  const listed = rows.data?.pages[0]?.listed ?? count;
  const left = listed - differences.length;
  const unit =
    kind === "repeated" ? "repeated key" : files.target || kind === "skipped" ? "row" : kind;

  return (
    <div id={id} className="rows enter" role="group" aria-label={`Rows of ${name}`}>
      <div className="rows-head">
        <ViewSwitch
          label={`Rows of ${name} shown`}
          view={kind}
          views={kinds.map(view)}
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
        <span className="rows-says">
          {found && isKind(kind)
            ? found[kind].says
            : ((table.exported && exportedSays[kind]) ?? says[kind])}
        </span>
      </div>
      {count > listed && (
        <p className="rows-note">
          <span className="chip chip-highlight">first {formatCount(listed)}</span>
          <span>
            Only the first {formatCount(listed)} of {countOf(count, unit)} are listed.
            {pick &&
              !files.target &&
              (pick.all
                ? ` The rest are written with them while ${views[kind].label} is checked for ${name}.`
                : ` The rest are not written unless ${views[kind].label} is checked for ${name}.`)}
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
          {isKind(kind) ? (
            <RowsTable
              store={store}
              state={state}
              place={place}
              kind={kind}
              label={`${view(kind).label} of ${name}`}
              differences={differences}
              every={every}
              files={files}
            />
          ) : (
            <AsideRows
              label={`${views[kind].label} of ${name}`}
              table={table}
              files={files}
              differences={differences}
            />
          )}
          <div className="rows-foot">
            <span role="status">
              {formatCount(differences.length)} of {countOf(count, unit)} shown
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
