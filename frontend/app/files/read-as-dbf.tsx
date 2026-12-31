import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import "@awesome.me/webawesome-pro/dist/components/radio/radio.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaRadioGroup from "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { create } from "@bufbuild/protobuf";
import { useState } from "react";

import {
  DataFileSchema,
  DbfDeleted,
  DbfLayoutSchema,
  type OpenFile,
} from "~/gen/dbselect/v1/files_pb";
import { formatCount } from "~/lib/text";
import { DOS_ENCODINGS, nameOf } from "./model";
import { Hint, PreviewTable, ReadAsFrame, type ReadAsProps } from "./read-as-frame";

/** beyondASCII reports a text that encodings read differently. */
const beyondASCII = (text: string) => [...text].some((c) => c.charCodeAt(0) > 127);

/** DbfForm is the encoding of a dBASE file's text, and what becomes of the rows it marks deleted. */
export function DbfForm({ file, onClose, onRead }: ReadAsProps<OpenFile>) {
  const path = file.file?.path ?? "";
  const read = (of = file.file?.dbf) => ({
    encoding: of?.encoding ?? "windows-1252",
    deleted: (of?.deleted || DbfDeleted.LEAVE_OUT) as DbfDeleted,
  });
  const current = read();
  const detected = read(file.detectedDbf);
  const [draft, setDraft] = useState(current);
  const same = (a: typeof draft, b: typeof draft) =>
    a.encoding === b.encoding && a.deleted === b.deleted;
  const asked = create(DataFileSchema, { path, dbf: create(DbfLayoutSchema, draft) });
  const from = file.dbfFacts?.encodingFrom ?? "";
  const states = from === "the file" ? "The file" : from;
  const deleted = file.dbfFacts?.deletedRows ?? 0n;
  const encodings = DOS_ENCODINGS.some((e) => e.value === detected.encoding)
    ? DOS_ENCODINGS
    : [{ value: detected.encoding, name: detected.encoding }, ...DOS_ENCODINGS];
  return (
    <ReadAsFrame
      shown={asked}
      asked={same(draft, detected) ? create(DataFileSchema, { path }) : asked}
      detected={same(draft, detected)}
      changed={!same(draft, current)}
      preview={(preview) => (
        <>
          <p className="text-quiet read-as-nothing">
            {preview &&
              (preview.result?.rows.some((r) => r.cells.some((c) => beyondASCII(c.text)))
                ? "The first rows with a letter outside ASCII, which the encoding changes."
                : "No value has a letter outside ASCII, so every encoding reads this file the same.")}
          </p>
          <PreviewTable preview={preview} />
        </>
      )}
      onDetected={() => setDraft(detected)}
      onClose={onClose}
      onRead={onRead}
    >
      <wa-select
        label="Encoding"
        value={draft.encoding}
        onInput={(e) => setDraft((d) => ({ ...d, encoding: String((e.target as WaSelect).value) }))}
      >
        {encodings.map((c) => (
          <wa-option key={c.value} value={c.value}>
            {c.name}
          </wa-option>
        ))}
        <span slot="hint">
          {from === ""
            ? "The file does not state its own."
            : `${states} states ${nameOf(encodings, detected.encoding)}.`}
        </span>
      </wa-select>
      <wa-radio-group
        label="Deleted rows"
        orientation="vertical"
        value={String(draft.deleted)}
        disabled={deleted === 0n}
        onInput={(e) =>
          setDraft((d) => ({
            ...d,
            deleted: Number((e.target as WaRadioGroup).value) as DbfDeleted,
          }))
        }
      >
        <wa-radio value={String(DbfDeleted.LEAVE_OUT)}>Leave them out</wa-radio>
        <wa-radio value={String(DbfDeleted.SHOW)}>Show them, marked</wa-radio>
        <wa-radio value={String(DbfDeleted.ONLY)}>Show only them</wa-radio>
        <Hint>
          {deleted === 0n
            ? "This file has no deleted row."
            : `dBASE and FoxPro leave them out. ${formatCount(deleted)} ${deleted === 1n ? "is" : "are"} marked deleted.`}
        </Hint>
      </wa-radio-group>
    </ReadAsFrame>
  );
}
