import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { type Ref, useEffect, useImperativeHandle, useRef, useState } from "react";

import { typed } from "~/lib/events";
import { formatCount } from "~/lib/text";

export interface GoToRowHandle {
  focus(): void;
}

/**
 * GoToRow is the pager's field for a row by its number in the file. A row the count has not reached yet is gone to
 * once it is, unless Escape gives up.
 */
export function GoToRow({
  ref,
  name,
  rows,
  counting,
  skips,
  ordered,
  why,
  onGo,
  onClear,
}: {
  ref?: Ref<GoToRowHandle>;
  /** name is the file's. */
  name: string;
  /** rows are those of the file found so far, every one once counting is over. */
  rows: number;
  counting: boolean;
  /** skips says that some numbers have no row, so that the last row's is not how many there are. */
  skips: boolean;
  /** ordered is false while a filter, a search, or a sort shows the rows otherwise than the file has them. */
  ordered: boolean;
  /** why the field is disabled; empty where it is not. */
  why: string;
  /** onGo is false where no row has the number. */
  onGo: (row: number) => Promise<boolean>;
  /** onClear shows the file's own rows in their order, and goes to one. */
  onClear: (row: number) => void;
}) {
  const field = useRef<WaInput>(null);
  const [value, setValue] = useState("");
  const [wanted, setWanted] = useState<number | null>(null);
  const [missing, setMissing] = useState<number | null>(null);
  useImperativeHandle(ref, () => ({ focus: () => field.current?.focus() }));

  const reached = wanted !== null && (wanted <= rows || (skips && !counting));
  const waiting = wanted !== null && !reached && counting;
  const past = wanted !== null && !reached && !counting;
  const go = useRef(onGo);
  go.current = onGo;
  useEffect(() => {
    if (wanted !== null && reached && ordered) {
      void go.current(wanted).then((found) => found || setMissing(wanted));
      setWanted(null);
    }
  }, [wanted, reached, ordered]);

  return (
    <div className="go-to-row">
      <wa-input
        ref={(el: WaInput | null) => {
          field.current = el;
        }}
        className="inline-label"
        type="number"
        size="s"
        label="Go to row"
        without-spin-buttons
        min={1}
        step={1}
        inputmode="numeric"
        autocomplete="off"
        disabled={why !== ""}
        title={why || undefined}
        value={value}
        onInput={(e) => {
          setValue(typed(e));
          setWanted(null);
          setMissing(null);
        }}
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            setWanted(null);
          } else if (e.key === "Enter") {
            e.preventDefault();
            const row = Number(value);
            setMissing(null);
            setWanted(Number.isSafeInteger(row) && row > 0 ? row : null);
          }
        }}
      ></wa-input>
      {missing !== null && (
        <span className="go-to-row-note field-error" role="status">
          No row here is number {formatCount(missing)}.
        </span>
      )}
      {wanted !== null && (
        <span className={past ? "go-to-row-note field-error" : "go-to-row-note"} role="status">
          {waiting &&
            `Row ${formatCount(wanted)} is not reached yet. It goes there when the count does.`}
          {past && `${name} has ${formatCount(rows)} ${rows === 1 ? "row" : "rows"}.`}
          {reached && !ordered && (
            <>
              The rows are filtered or sorted, so row {formatCount(wanted)} is not in its place.
              <wa-button size="s" appearance="plain" onClick={() => onClear(wanted)}>
                Clear filters and go
              </wa-button>
            </>
          )}
        </span>
      )}
    </div>
  );
}
