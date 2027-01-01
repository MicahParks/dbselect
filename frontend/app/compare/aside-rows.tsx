import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId, useState } from "react";

import type {
  DataDifference,
  DataRepeat,
  DataRepeatedRow,
  DataTable,
} from "~/gen/dbselect/v1/data_compare_pb";
import { countOf, formatCount } from "~/lib/text";
import { comparedColumns } from "./data-plan";
import { keyPlaces, valueText } from "./data-rows";
import { type FileSides, sidesOf } from "./files";
import { Value } from "./row-value";

/** PLACES is how many of a key's rows are named by their place on one line. */
const PLACES = 5;

/** whereRepeated says how many rows of a side have a key, and where they are in a file: "3 rows in orders (rows 12, 80, 91)". */
function whereRepeated(rows: readonly DataRepeatedRow[], count: bigint, side: string): string {
  const places = rows.flatMap((r) => (r.number > 0n ? [formatCount(r.number)] : []));
  const more = Number(count) - Math.min(places.length, PLACES);
  const at =
    places.length === 0
      ? ""
      : ` (${count === 1n ? "row" : "rows"} ${places.slice(0, PLACES).join(", ")}${more > 0 ? `, and ${formatCount(more)} more` : ""})`;
  return `${countOf(Number(count), "row")} in ${side}${at}`;
}

/** Repeated is one key that several rows of a side have, and the rows themselves once it is open. */
function Repeated({
  table,
  repeat,
  files,
}: {
  table: DataTable;
  repeat: DataRepeat;
  files: FileSides;
}) {
  const id = useId();
  const [open, setOpen] = useState(false);
  const columns = comparedColumns(table);
  const sides = sidesOf(table, files);
  const first = (repeat.source[0] ?? repeat.target[0])?.values ?? [];
  const key = keyPlaces(table)
    .map((place) => `${columns[place]!.target} = ${valueText(first[place])}`)
    .join(", ");
  const found = [
    repeat.sourceRows > 0n && whereRepeated(repeat.source, repeat.sourceRows, sides.source),
    repeat.targetRows > 0n && whereRepeated(repeat.target, repeat.targetRows, sides.target),
  ].filter((words) => words !== false);
  return (
    <li className="aside-row">
      <wa-button
        size="s"
        appearance="plain"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        onClick={() => setOpen(!open)}
      >
        <span slot="start">
          <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
        </span>
        <span className="wa-visually-hidden">Rows of </span>
        <span className="mono">{key}</span>
      </wa-button>
      <span className="text-quiet">{found.join(" · ")}</span>
      {open && (
        <div id={id} className="data-table-scroll aside-whole">
          <table className="data-table rows-table">
            <caption className="wa-visually-hidden">Rows of {key}</caption>
            <thead>
              <tr>
                <th scope="col">Side</th>
                <th scope="col">Row</th>
                {columns.map((c) => (
                  <th key={c.target} scope="col">
                    {c.target}
                  </th>
                ))}
                <th className="rows-rest" aria-hidden="true"></th>
              </tr>
            </thead>
            <tbody>
              {[
                { side: sides.source, rows: repeat.source },
                { side: sides.target, rows: repeat.target },
              ].flatMap(({ side, rows }) =>
                rows.map((row, i) => (
                  <tr key={`${side} ${i}`}>
                    <td>{side}</td>
                    <td className="mono">{row.number > 0n ? formatCount(row.number) : ""}</td>
                    {row.values.map((value, place) => (
                      <td key={place} className="mono">
                        <Value value={value} />
                      </td>
                    ))}
                    <td className="rows-rest" aria-hidden="true"></td>
                  </tr>
                )),
              )}
            </tbody>
          </table>
        </div>
      )}
    </li>
  );
}

/** AsideRows are what a compare with a file set aside: its repeated keys, or its rows the target cannot hold. */
export function AsideRows({
  label,
  table,
  files,
  differences,
}: {
  label: string;
  table: DataTable;
  files: FileSides;
  differences: readonly DataDifference[];
}) {
  return (
    <ul className="aside-rows" aria-label={label}>
      {differences.map((d) => {
        if (d.repeat) {
          return <Repeated key={d.id} table={table} repeat={d.repeat} files={files} />;
        }
        const row = d.notCompared;
        return (
          row && (
            <li key={d.id} className="aside-row">
              <strong>{row.number > 0n ? `Row ${formatCount(row.number)}` : "Deleted row"}</strong>
              {row.column !== "" && (
                <span className="mono">
                  {row.column} = <Value value={row.value} />
                </span>
              )}
              <span className="text-quiet">{row.reason}</span>
            </li>
          )
        );
      })}
    </ul>
  );
}
