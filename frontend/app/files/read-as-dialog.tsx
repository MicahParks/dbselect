import "@awesome.me/webawesome-pro/dist/components/button/button.js";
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
import { keepPreviousData, useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import {
  type CsvLayout,
  CsvLayoutSchema,
  type DataFile,
  DataFileSchema,
  type OpenFile,
} from "~/gen/dbselect/v1/files_pb";
import { client } from "~/lib/api";
import { own, typed } from "~/lib/events";
import { useMedia } from "~/lib/media";
import { countOf } from "~/lib/text";
import { DELIMITERS, ENCODINGS, fileName, nameOf, QUOTES } from "./model";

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
  return (
    <wa-dialog
      label={`Read ${fileName(file.file?.path ?? "")} as`}
      open={open}
      onwa-after-hide={own(onClose)}
      style={{ "--width": "44rem" }}
    >
      {open && <ReadAsForm file={file} onClose={onClose} onRead={onRead} />}
    </wa-dialog>
  );
}

function ReadAsForm({
  file,
  onClose,
  onRead,
}: {
  file: OpenFile;
  onClose: () => void;
  onRead: (file: DataFile) => Promise<unknown>;
}) {
  const narrow = useMedia("(width < 40rem)");
  const path = file.file?.path ?? "";
  const current = settingsOf(file.file?.csv);
  const detected = settingsOf(file.detected);
  const [draft, setDraft] = useState(current);
  const [other, setOther] = useState(!DELIMITERS.some((d) => d.value === current.delimiter));
  const set = (patch: Partial<Settings>) => setDraft((d) => ({ ...d, ...patch }));
  const valid = draft.delimiter.length === 1;
  const asked = create(DataFileSchema, { path, csv: create(CsvLayoutSchema, draft) });
  const preview = useQuery({
    queryKey: ["previewFile", path, draft],
    queryFn: async () => (await client.previewFile({ file: asked })).preview,
    enabled: valid,
    placeholderData: keepPreviousData,
    staleTime: 0,
    gcTime: 0,
  });
  const read = useMutation({
    // What was detected is left to be detected, so a file that changes is looked at afresh.
    mutationFn: () => onRead(same(draft, detected) ? create(DataFileSchema, { path }) : asked),
    onSuccess: onClose,
  });
  const orientation = narrow ? "vertical" : "horizontal";
  const hint = (differs: boolean, was: string, otherwise?: string) => {
    const words = [otherwise, differs ? `Detected: ${was}.` : undefined].filter(Boolean).join(" ");
    return words === "" ? undefined : <span slot="hint">{words}</span>;
  };
  const columns = preview.data?.result?.columns ?? [];
  return (
    <>
      <div className="wa-stack wa-gap-l read-as">
        <p className="text-quiet read-as-lead">
          Changing this reads the file again from its start. The file is not changed.
        </p>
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
        <section className="wa-stack wa-gap-2xs" aria-label="Preview">
          <span className="eyebrow">Preview</span>
          {preview.error ? (
            <ErrorCallout title="It does not read this way" error={preview.error} />
          ) : (
            <div
              className="read-as-preview"
              data-busy={preview.isFetching}
              aria-busy={preview.isFetching}
              tabIndex={0}
              role="region"
              aria-label="The first rows"
            >
              <table className="mono">
                <thead>
                  <tr>
                    {columns.map((c) => (
                      <th key={c.name} scope="col">
                        {c.name}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {preview.data?.result?.rows.map((row, i) => (
                    <tr key={i}>
                      {row.cells.map((cell, j) => (
                        <td key={j}>
                          {cell.absent ? (
                            <span className="text-quiet">no field</span>
                          ) : cell.isNull ? (
                            <span className="text-quiet">NULL</span>
                          ) : (
                            cell.text
                          )}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {columns.length > 0 && (
            <span className="text-quiet read-as-count">{countOf(columns.length, "column")}</span>
          )}
        </section>
        {read.error && <ErrorCallout title="The file was not read again" error={read.error} />}
      </div>
      <wa-button
        slot="footer"
        className="dialog-footer-start"
        appearance="plain"
        disabled={same(draft, detected)}
        onClick={() => {
          setDraft(detected);
          setOther(!DELIMITERS.some((d) => d.value === detected.delimiter));
        }}
      >
        Use what was detected
      </wa-button>
      <wa-button slot="footer" appearance="plain" onClick={onClose}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        className="cta"
        disabled={!valid || same(draft, current)}
        loading={read.isPending}
        onClick={() => read.mutate()}
      >
        Read again
      </wa-button>
    </>
  );
}
