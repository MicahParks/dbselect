import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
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
  type CsvLayout,
  CsvLayoutSchema,
  type DataFile,
  DataFileSchema,
  type OpenFile,
} from "~/gen/dbselect/v1/files_pb";
import { own, typed } from "~/lib/events";
import { useMedia } from "~/lib/media";
import { DELIMITERS, ENCODINGS, fileName, kindOf, nameOf, QUOTES } from "./model";
import { DbfForm } from "./read-as-dbf";
import { ReadAsFrame, type ReadAsProps } from "./read-as-frame";
import { JsonForm } from "./read-as-json";
import { SheetForm } from "./read-as-sheet";

/** Settings are how a file is to be read, whichever of it was detected. */
type Settings = Pick<CsvLayout, "delimiter" | "quote" | "header" | "encoding">;

const settingsOf = (l: CsvLayout | undefined): Settings => ({
  delimiter: l?.delimiter ?? ",",
  quote: l?.quote ?? '"',
  header: l?.header ?? true,
  encoding: l?.encoding ?? "utf-8",
});

const same = (a: Settings, b: Settings) =>
  a.delimiter === b.delimiter &&
  a.quote === b.quote &&
  a.header === b.header &&
  a.encoding === b.encoding;

const forms = { csv: CsvForm, json: JsonForm, sheet: SheetForm, dbf: DbfForm };

/** ReadAsDialog changes how a file's bytes are read as rows, showing its first ones as the choices read them. */
export function ReadAsDialog({
  file,
  open,
  onClose,
  onRead,
}: {
  file: OpenFile;
  open: boolean;
  onClose: () => void;
  onRead: (file: DataFile) => Promise<unknown>;
}) {
  const Form = forms[kindOf(file)];
  const name = fileName(file.file?.path ?? "");
  const of = file.sheet && file.sheetFacts && file.sheetFacts.sheets > 1;
  return (
    <wa-dialog
      label={of ? `Read ${file.sheet?.name} of ${name} as` : `Read ${name} as`}
      open={open}
      onwa-after-hide={own(onClose)}
      style={{ "--width": "44rem" }}
    >
      {open && <Form file={file} onClose={onClose} onRead={onRead} />}
    </wa-dialog>
  );
}

function CsvForm({ file, onClose, onRead }: ReadAsProps<OpenFile>) {
  const narrow = useMedia("(width < 40rem)");
  const path = file.file?.path ?? "";
  const current = settingsOf(file.file?.csv);
  const detected = settingsOf(file.detected);
  const [draft, setDraft] = useState(current);
  const [other, setOther] = useState(!DELIMITERS.some((d) => d.value === current.delimiter));
  const set = (patch: Partial<Settings>) => setDraft((d) => ({ ...d, ...patch }));
  const asked = create(DataFileSchema, { path, csv: create(CsvLayoutSchema, draft) });
  const orientation = narrow ? "vertical" : "horizontal";
  const hint = (differs: boolean, was: string, otherwise?: string) => {
    const words = [otherwise, differs ? `Detected: ${was}.` : undefined].filter(Boolean).join(" ");
    return words === "" ? undefined : <span slot="hint">{words}</span>;
  };
  return (
    <ReadAsFrame
      shown={asked}
      // What was detected is left to be detected, so a file that changes is looked at afresh.
      asked={same(draft, detected) ? create(DataFileSchema, { path }) : asked}
      detected={same(draft, detected)}
      changed={!same(draft, current)}
      valid={draft.delimiter.length === 1}
      onDetected={() => {
        setDraft(detected);
        setOther(!DELIMITERS.some((d) => d.value === detected.delimiter));
      }}
      onClose={onClose}
      onRead={onRead}
    >
      <div className="wa-stack wa-gap-s">
        <wa-radio-group
          label="Delimiter"
          orientation={orientation}
          value={other ? "other" : draft.delimiter}
          onInput={(e) => {
            const value = String((e.target as WaRadioGroup).value ?? ",");
            setOther(value === "other");
            if (value !== "other") {
              set({ delimiter: value });
            }
          }}
        >
          {DELIMITERS.map((d) => (
            <wa-radio key={d.name} appearance="button" value={d.value}>
              {d.name}
            </wa-radio>
          ))}
          <wa-radio appearance="button" value="other">
            Other
          </wa-radio>
          {hint(
            draft.delimiter !== detected.delimiter,
            nameOf(DELIMITERS, detected.delimiter).toLowerCase(),
          )}
        </wa-radio-group>
        {other && (
          <wa-input
            className="mono-value read-as-character"
            label="Delimiter character"
            maxlength={1}
            autocomplete="off"
            value={draft.delimiter}
            onInput={(e) => set({ delimiter: typed(e) })}
          ></wa-input>
        )}
      </div>
      <wa-select
        label="Encoding"
        value={draft.encoding}
        onInput={(e) => set({ encoding: String((e.target as WaSelect).value) })}
      >
        {ENCODINGS.map((c) => (
          <wa-option key={c.value} value={c.value}>
            {c.name}
          </wa-option>
        ))}
        {hint(draft.encoding !== detected.encoding, nameOf(ENCODINGS, detected.encoding))}
      </wa-select>
      <wa-switch
        checked={draft.header}
        onInput={(e) => set({ header: (e.target as WaSwitch).checked })}
      >
        The first row holds the column names
        {hint(
          draft.header !== detected.header,
          detected.header ? "a header row" : "no header row",
          draft.header ? undefined : "Columns are named column_1, column_2, and so on.",
        )}
      </wa-switch>
      <wa-radio-group
        label="Quoting"
        orientation={orientation}
        value={draft.quote || "none"}
        onInput={(e) => {
          const value = String((e.target as WaRadioGroup).value ?? "none");
          set({ quote: value === "none" ? "" : value });
        }}
      >
        {QUOTES.map((q) => (
          <wa-radio key={q.name} appearance="button" value={q.value || "none"}>
            {q.name}
          </wa-radio>
        ))}
        {hint(
          draft.quote !== detected.quote,
          nameOf(QUOTES, detected.quote).toLowerCase(),
          "A quoted field may hold the delimiter and line breaks.",
        )}
      </wa-radio-group>
    </ReadAsFrame>
  );
}
