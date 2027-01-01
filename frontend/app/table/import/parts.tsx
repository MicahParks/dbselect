import "@awesome.me/webawesome-pro/dist/components/file-input/file-input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/progress-bar/progress-bar.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaFileInput from "@awesome.me/webawesome-pro/dist/components/file-input/file-input.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { type ReactNode, useEffect, useRef, useState } from "react";

import { Elapsed } from "~/components/feedback";
import { formatCount } from "~/lib/text";
import { DELIMITERS } from "./csv";
import { TEXT_ENCODINGS } from "./decode";
import type { CellValue, Layout } from "./model";

/** The start of a file that is read to tell its layout. */
export const SAMPLE_BYTES = 256 * 1024;
/** How many of a file's rows are shown before they are inserted. */
export const PREVIEW_ROWS = 5;

const delimiterNames: Record<string, string> = {
  ",": "Comma",
  ";": "Semicolon",
  "\t": "Tab",
  "|": "Pipe",
};

/**
 * FileField takes the file an import reads, or none once it is taken away. A file once chosen is what the dialog is
 * about: the place to drop one gives its room to what follows.
 */
export function FileField({
  disabled,
  refused,
  onFile,
}: {
  disabled: boolean;
  /** refused is a file that no second try reads: the field is emptied for another. */
  refused: boolean;
  onFile: (file: File | undefined) => void;
}) {
  const [chosen, setChosen] = useState(false);
  const input = useRef<WaFileInput | null>(null);
  useEffect(() => {
    if (refused && input.current) {
      input.current.files = [];
      setChosen(false);
    }
  }, [refused]);
  return (
    <wa-file-input
      ref={(el) => {
        input.current = el;
      }}
      className="import-file"
      data-chosen={chosen || undefined}
      label="File"
      hint="CSV, Parquet, or JSON as an array of objects or an object per line. A CSV or JSON file of any size."
      accept=".csv,.tsv,.txt,.json,.jsonl,.ndjson,.parquet,text/csv,application/json"
      disabled={disabled}
      onInput={(e) => {
        const file = (e.target as WaFileInput).files[0];
        setChosen(file !== undefined);
        onFile(file);
      }}
    ></wa-file-input>
  );
}

/** LayoutFields are how a file is read, which its start is a guess at: a JSON file's encoding, and nothing of Parquet's. */
export function LayoutFields({
  layout,
  emptyIsNull,
  disabled,
  onLayout,
  onEmptyIsNull,
}: {
  layout: Layout;
  emptyIsNull: boolean;
  disabled: boolean;
  onLayout: (layout: Layout) => void;
  onEmptyIsNull: (emptyIsNull: boolean) => void;
}) {
  if (layout.format === "parquet") {
    return (
      <p className="form-note text-quiet">
        A Parquet file names its own columns and types, so there is nothing to set.
      </p>
    );
  }
  const encoding = (
    <wa-select
      className="import-delimiter"
      label="Encoding"
      size="s"
      value={layout.encoding}
      disabled={disabled}
      onInput={(e) => onLayout({ ...layout, encoding: String((e.target as WaSelect).value) })}
    >
      {TEXT_ENCODINGS.map(({ value, name }) => (
        <wa-option key={value} value={value}>
          {name}
        </wa-option>
      ))}
    </wa-select>
  );
  if (layout.format !== "csv") {
    return <div className="import-layout">{encoding}</div>;
  }
  return (
    <div className="import-layout">
      <wa-select
        className="import-delimiter"
        label="Delimiter"
        size="s"
        value={String(DELIMITERS.indexOf(layout.delimiter))}
        disabled={disabled}
        onInput={(e) =>
          onLayout({
            ...layout,
            delimiter: DELIMITERS[Number((e.target as WaSelect).value)] ?? ",",
          })
        }
      >
        {DELIMITERS.map((delimiter, i) => (
          <wa-option key={delimiter} value={String(i)}>
            {delimiterNames[delimiter]}
          </wa-option>
        ))}
      </wa-select>
      {encoding}
      <wa-switch
        size="s"
        checked={layout.header}
        disabled={disabled}
        onInput={(e) => onLayout({ ...layout, header: (e.target as WaSwitch).checked })}
      >
        First row is a header
      </wa-switch>
      <wa-switch
        size="s"
        checked={emptyIsNull}
        disabled={disabled}
        onInput={(e) => onEmptyIsNull((e.target as WaSwitch).checked)}
      >
        Empty fields are NULL
      </wa-switch>
    </div>
  );
}

/** RowsTable is some of a file's rows as they will be inserted, under the columns they go to. */
export function RowsTable({
  caption,
  columns,
  rows,
  className = "",
}: {
  caption: string;
  columns: string[];
  rows: CellValue[][];
  className?: string;
}) {
  return (
    <div className="data-table-scroll">
      <table className={`data-table import-table ${className}`.trim()}>
        <caption>{caption}</caption>
        <thead>
          <tr>
            {columns.map((column, i) => (
              <th key={i} className="mono">
                {column}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row, r) => (
            <tr key={r}>
              {row.map((cell, c) => (
                <td key={c} className="mono">
                  {cell.isNull ? <span className="import-null">NULL</span> : cell.text}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** previewCaption says what a table of a file's first rows shows. */
export function previewCaption(rows: number): string {
  return `The first ${rows === 1 ? "row" : `${rows} rows`} as they will be inserted.`;
}

/**
 * ImportProgress is how far an import is: the rows the database has taken, sent, of every one the file has. partly is
 * what the engine says of an import it does not hold in a transaction.
 */
export function ImportProgress({
  every,
  sent,
  partly = "",
}: {
  every: number;
  sent: number;
  partly?: string;
}) {
  return (
    <ProgressLine label="Import progress" done={sent / every}>
      {formatCount(sent)} of {formatCount(every)} rows sent.{" "}
      {partly || "Nothing is kept until the last one is."}
    </ProgressLine>
  );
}

/** ProgressLine is a bar, what it counts, and the seconds since it was drawn. */
export function ProgressLine({
  label,
  done,
  children,
}: {
  label: string;
  /** done is how much is done, up to 1. */
  done: number;
  children: ReactNode;
}) {
  return (
    <div className="import-progress enter">
      <wa-progress-bar label={label} value={done * 100}></wa-progress-bar>
      <span className="import-progress-text" role="status">
        <span>{children}</span>
        <Elapsed />
      </span>
    </div>
  );
}
