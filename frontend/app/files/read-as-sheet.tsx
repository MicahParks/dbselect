import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import "@awesome.me/webawesome-pro/dist/components/radio/radio.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaRadioGroup from "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { create } from "@bufbuild/protobuf";
import { useState } from "react";

import {
  DataFileSchema,
  type FilePreview,
  type NamedRange,
  type OpenFile,
  type SheetLayout,
  SheetLayoutSchema,
  WorkbookLayoutSchema,
} from "~/gen/dbselect/v1/files_pb";
import { typed } from "~/lib/events";
import { useMedia } from "~/lib/media";
import { countOf, formatCount } from "~/lib/text";
import { Hint, ReadAsFrame, type ReadAsProps } from "./read-as-frame";
import { rangeProblem } from "./model";

type Draft = Pick<SheetLayout, "range" | "headerRow" | "headerRows" | "fillMerged" | "shown">;

const draftOf = (l: SheetLayout | undefined): Draft => ({
  range: l?.range ?? "",
  headerRow: l?.headerRow ?? 0,
  headerRows: l?.headerRows || 1,
  fillMerged: l?.fillMerged ?? false,
  shown: l?.shown ?? false,
});

const same = (a: Draft, b: Draft) =>
  a.range === b.range &&
  a.headerRow === b.headerRow &&
  a.fillMerged === b.fillMerged &&
  a.shown === b.shown &&
  (a.headerRow === 0 || a.headerRows === b.headerRows);

/** SheetForm is which cells of a sheet are read, and which of its rows name the columns. */
export function SheetForm({ file, onClose, onRead }: ReadAsProps<OpenFile>) {
  const narrow = useMedia("(width < 40rem)");
  const path = file.file?.path ?? "";
  const name = file.sheet?.name ?? "";
  const facts = file.sheetFacts;
  const current = draftOf(file.sheet);
  // A table added to the file is of its range, whatever else is detected in it.
  const added = file.added !== "";
  const detected = {
    ...draftOf(file.detectedSheet),
    ...(added ? { range: current.range } : {}),
  };
  const [draft, setDraft] = useState(current);
  const [ranged, setRanged] = useState(current.range !== "");
  // A row that is asked for as the header stays in the field while the choice is that none is.
  const [row, setRow] = useState(current.headerRow || detected.headerRow || 1);
  const [said, setSaid] = useState("");
  const set = (patch: Partial<Draft>) => setDraft((d) => ({ ...d, ...patch }));
  const names = facts?.names ?? [];
  const wrong = ranged ? rangeProblem(draft.range, names) : "";
  const range = ranged ? draft.range.trim() : "";
  const chosen: Draft = { ...draft, range };
  const sheetFile = (sheet: Partial<Draft>) =>
    create(DataFileSchema, {
      path,
      workbook: create(WorkbookLayoutSchema, {
        sheets: [create(SheetLayoutSchema, { name, ...sheet })],
      }),
    });
  const headed = (n: number) => {
    setRow(n);
    set({ headerRow: n });
  };
  return (
    <ReadAsFrame
      // The preview shows the sheet's own rows, whichever of them is the header.
      shown={sheetFile({ range })}
      asked={sheetFile(!same(chosen, detected) ? chosen : added ? { range } : {})}
      detected={same(chosen, detected)}
      changed={!same(chosen, current)}
      valid={(!ranged || range !== "") && wrong === ""}
      count={false}
      preview={(preview) => (
        <SheetPreview
          preview={preview}
          header={draft.headerRow}
          rows={draft.headerRows}
          onHeader={(n) => {
            headed(n);
            const above = previewNumbers(preview).filter((r) => r < n).length;
            setSaid(
              `Row ${n} is the header. ${above === 0 ? "No row is" : above === 1 ? "1 row is" : `${above} rows are`} above it.`,
            );
          }}
        />
      )}
      onDetected={() => {
        setDraft(detected);
        setRanged(detected.range !== "");
        setRow(detected.headerRow || 1);
      }}
      onClose={onClose}
      onRead={onRead}
    >
      <div className="wa-stack wa-gap-s">
        <wa-radio-group
          label="Range"
          orientation={narrow ? "vertical" : "horizontal"}
          value={ranged ? "range" : "all"}
          onInput={(e) => setRanged((e.target as WaRadioGroup).value === "range")}
        >
          <wa-radio value="all">The cells in use</wa-radio>
          <wa-radio value="range">A range</wa-radio>
          {!ranged && current.range === "" && facts?.range && <Hint>{facts.range}.</Hint>}
        </wa-radio-group>
        {ranged && (
          <RangeFields
            value={draft.range}
            names={names}
            wrong={wrong}
            onChange={(range) => set({ range })}
          />
        )}
      </div>
      <div className="wa-stack wa-gap-s">
        <wa-radio-group
          label="Header"
          orientation={narrow ? "vertical" : "horizontal"}
          value={draft.headerRow === 0 ? "none" : "row"}
          onInput={(e) => set({ headerRow: (e.target as WaRadioGroup).value === "none" ? 0 : row })}
        >
          <wa-radio value="none">No header row</wa-radio>
          <wa-radio value="row">Starts at a row</wa-radio>
          <Hint
            was={
              draft.headerRow === detected.headerRow
                ? undefined
                : detected.headerRow === 0
                  ? "no header row"
                  : `row ${detected.headerRow}`
            }
          >
            {draft.headerRow === 0
              ? "Columns are named column_1, column_2, and so on."
              : draft.headerRows > 1
                ? "Their texts are joined into one name, a merged cell's repeated over its columns."
                : "The rows above it are left out."}
          </Hint>
        </wa-radio-group>
        {draft.headerRow > 0 && (
          <div className="read-as-range">
            <wa-input
              type="number"
              label="Header starts at row"
              min={1}
              max={1048576}
              step={1}
              value={String(draft.headerRow)}
              onInput={(e) => headed(Math.max(1, Math.floor(Number(typed(e))) || 1))}
            ></wa-input>
            <wa-input
              type="number"
              label="Header rows"
              min={1}
              max={20}
              step={1}
              value={String(draft.headerRows)}
              onInput={(e) =>
                set({ headerRows: Math.min(20, Math.max(1, Math.floor(Number(typed(e))) || 1)) })
              }
            ></wa-input>
          </div>
        )}
      </div>
      <wa-switch
        checked={draft.fillMerged}
        onInput={(e) => set({ fillMerged: (e.target as WaSwitch).checked })}
      >
        Repeat a merged cell's value in every cell it covers
        <span slot="hint">Off, only its first cell holds the value, as the file does.</span>
      </wa-switch>
      <wa-switch
        checked={draft.shown}
        onInput={(e) => set({ shown: (e.target as WaSwitch).checked })}
      >
        Show each value as the sheet does, beside the stored one
        <span slot="hint">
          As 5% beside 0.05. A filter, a query, and an export use the stored one.
        </span>
      </wa-switch>
      {facts !== undefined && facts.emptyRows > 0n && (
        <p className="text-quiet read-as-lead">
          {facts.emptyRows === 1n ? "1 row" : `${formatCount(facts.emptyRows)} rows`} with no cell
          filled {facts.emptyRows === 1n ? "is" : "are"} left out, and keep{" "}
          {facts.emptyRows === 1n ? "its number" : "their numbers"}.
        </p>
      )}
      <span className="wa-visually-hidden" role="status">
        {said}
      </span>
    </ReadAsFrame>
  );
}

function previewNumbers(preview: FilePreview | undefined): number[] {
  return preview?.result?.rows.map((r) => Number(r.number)) ?? [];
}

/** RangeFields are a range as it is typed, or picked from the names the workbook gives some. */
export function RangeFields({
  value,
  names,
  wrong,
  onChange,
}: {
  value: string;
  names: readonly NamedRange[];
  wrong: string;
  onChange: (range: string) => void;
}) {
  return (
    <div className="read-as-range">
      <wa-input
        className="mono-value"
        label="Cells"
        placeholder="B3:H1204"
        autocomplete="off"
        spellcheck={false}
        value={value}
        onInput={(e) => onChange(typed(e))}
      >
        <span slot="hint">
          {wrong !== "" ? (
            <span className="field-error">{wrong}</span>
          ) : names.length > 0 ? (
            "As Excel writes it, or a name from the list."
          ) : (
            "As Excel writes it."
          )}
        </span>
      </wa-input>
      {names.length > 0 && (
        <wa-select
          label="Names and tables on this sheet"
          placeholder="Pick one"
          value={names.some((n) => n.name === value) ? value : ""}
          onInput={(e) => onChange(String((e.target as WaSelect).value))}
        >
          {names.map((n) => (
            <wa-option key={n.name} value={n.name}>
              {n.name} · {n.range}
            </wa-option>
          ))}
        </wa-select>
      )}
    </div>
  );
}

/** SheetPreview is a sheet's first rows under Excel's letters, each row's number a way to make it the header. */
export function SheetPreview({
  preview,
  header,
  rows,
  onHeader,
}: {
  preview: FilePreview | undefined;
  header: number;
  rows: number;
  /** onHeader makes a row the header, where one can be picked. */
  onHeader?: (row: number) => void;
}) {
  if (!preview?.result) {
    return null;
  }
  const { columns } = preview.result;
  if (columns.length === 0) {
    return <p className="text-quiet read-as-nothing">No cell is filled here.</p>;
  }
  return (
    <table className="mono read-as-sheet">
      <caption className="wa-visually-hidden">
        The first {countOf(preview.result.rows.length, "row")} of the sheet
      </caption>
      <thead>
        <tr>
          <th scope="col">
            <span className="wa-visually-hidden">Row</span>
          </th>
          {columns.map((c) => (
            <th key={c.name} scope="col">
              {c.name}
            </th>
          ))}
        </tr>
      </thead>
      <tbody>
        {preview.result.rows.map((row) => {
          const n = Number(row.number);
          const state =
            header === 0 || n >= header + rows ? undefined : n < header ? "above" : "header";
          return (
            <tr key={n} data-row={state}>
              <th scope="row">
                {onHeader ? (
                  <button
                    type="button"
                    title={`Make row ${n} the header`}
                    onClick={() => onHeader(n)}
                  >
                    <span className="wa-visually-hidden">Make row </span>
                    {n}
                    <span className="wa-visually-hidden"> the header</span>
                  </button>
                ) : (
                  n
                )}
                {state && (
                  <span className="read-as-mark">{state === "above" ? "left out" : "header"}</span>
                )}
              </th>
              {row.cells.map((cell, j) => (
                <td key={j}>
                  {cell.note !== "" ? <span className="text-quiet">{cell.note}</span> : cell.text}
                </td>
              ))}
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}
