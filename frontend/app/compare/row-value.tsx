import type { DataDifference, DataValue } from "~/gen/dbselect/v1/data_compare_pb";
import { valuesOf } from "./data-rows";
import type { Kind } from "./data-selection";

/** Value is one compared value: NULL told from empty text, and a value longer than its text here marked. */
export function Value({ value }: { value: DataValue | undefined }) {
  if (value?.absent) {
    return <span className="row-absent">no field</span>;
  }
  if (!value || value.null) {
    return <span className="row-absent">NULL</span>;
  }
  return (
    <>
      {value.text === "" ? (
        <span className="row-absent">empty</span>
      ) : (
        <span className="row-text">{value.text}</span>
      )}
      {value.truncated && (
        <span className="chip chip-quiet row-cut">
          cut<span className="wa-visually-hidden">: the value is longer than is shown</span>
        </span>
      )}
    </>
  );
}

/**
 * RowValue is one column of a row that differs. Where the two sides differ in it, the target's value is struck
 * and the source's, which a sync writes, follows it, as a pending change's. A long value, where the row is read
 * whole, scrolls in a box of its own that the keyboard reaches.
 */
export function RowValue({
  d,
  kind,
  place,
  long = false,
}: {
  d: DataDifference;
  kind: Kind;
  place: number;
  long?: boolean;
}) {
  const box = long ? { tabIndex: 0, "data-long": "true" } : {};
  if (kind !== "update" || !d.changed.includes(place)) {
    const value = <Value value={valuesOf(d, kind)[place]} />;
    return long ? <span {...box}>{value}</span> : value;
  }
  return (
    <span className="row-change">
      <span className="row-was" {...box}>
        <Value value={d.target[place]} />
      </span>
      <span className="wa-visually-hidden"> becomes </span>
      <span className="row-new" {...box}>
        <Value value={d.source[place]} />
      </span>
    </span>
  );
}
