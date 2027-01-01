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
  type JsonArray,
  JsonLayoutSchema,
  JsonRows,
  type OpenFile,
} from "~/gen/dbselect/v1/files_pb";
import { formatCount } from "~/lib/text";
import { jsonOf } from "./model";
import { Hint, ReadAsFrame, type ReadAsProps } from "./read-as-frame";

/** EVERY_LEVEL is more levels than nested objects have. */
const EVERY_LEVEL = 100;

function holds({ elements, objects }: JsonArray): string {
  const what = objects > 0n ? objects : elements;
  const name = objects > 0n ? "object" : "value";
  return `${formatCount(what)} ${name}${what === 1n ? "" : "s"}`;
}

/** ArrayOptions are the arrays inside a file, each by its path and what it holds. */
export function ArrayOptions({ arrays }: { arrays: readonly JsonArray[] }) {
  return arrays.map((array) => (
    <wa-option key={array.path} value={array.path} label={`${array.path} · ${holds(array)}`}>
      <span className="mono">{array.path}</span> · {holds(array)}
    </wa-option>
  ));
}

/** JsonForm is how a JSON file's rows are found, and whether nested objects are columns. */
export function JsonForm({ file, onClose, onRead }: ReadAsProps<OpenFile>) {
  const path = file.file?.path ?? "";
  const read = (of = jsonOf(file)) => ({
    rows: of?.rows ?? JsonRows.ARRAY,
    path: of?.path ?? "",
    levels: of?.levels ?? 0,
  });
  const current = read();
  // A table added to the file is always read as it was asked for.
  const detected = file.added === "" ? read(file.detectedJson) : current;
  const [draft, setDraft] = useState(current);
  const same = (a: typeof draft, b: typeof draft) =>
    a.rows === b.rows && a.levels === b.levels && (a.rows !== JsonRows.INSIDE || a.path === b.path);
  const found = file.detectedJson?.rows ?? JsonRows.ARRAY;
  const lines = found === JsonRows.LINES || found === JsonRows.VALUES;
  const one = found === JsonRows.INSIDE || found === JsonRows.OBJECT;
  const choices = [
    {
      rows: JsonRows.ARRAY,
      name: "The elements of the top array",
      why: found === JsonRows.ARRAY ? "" : "The file is not an array.",
    },
    {
      rows: found === JsonRows.VALUES ? JsonRows.VALUES : JsonRows.LINES,
      name: found === JsonRows.VALUES ? "Each value" : "Each line",
      why: lines ? "" : "The file is one value over all its lines.",
    },
    {
      rows: JsonRows.INSIDE,
      name: "The elements of an array inside",
      why: file.arrays.length > 0 ? "" : one ? "No array is in it." : "The file is not one object.",
    },
    {
      rows: JsonRows.OBJECT,
      name: "The one object, as one row",
      why: one ? "" : "The file is not one object.",
    },
  ];
  const asked = create(DataFileSchema, {
    path,
    json: create(JsonLayoutSchema, {
      ...draft,
      path: draft.rows === JsonRows.INSIDE ? draft.path : "",
    }),
  });
  return (
    <ReadAsFrame
      shown={asked}
      asked={file.added === "" && same(draft, detected) ? create(DataFileSchema, { path }) : asked}
      detected={same(draft, detected)}
      changed={!same(draft, current)}
      onDetected={() => setDraft(detected)}
      onClose={onClose}
      onRead={onRead}
    >
      <wa-radio-group
        label="Rows are"
        orientation="vertical"
        value={String(draft.rows)}
        onInput={(e) => {
          const rows = Number((e.target as WaRadioGroup).value) as JsonRows;
          setDraft((d) => ({ ...d, rows, path: d.path || (file.arrays[0]?.path ?? "") }));
        }}
      >
        {choices.map((c) => (
          <wa-radio key={c.name} value={String(c.rows)} disabled={c.why !== ""}>
            {c.name}
            {c.why !== "" && <span className="text-quiet read-as-why">{c.why}</span>}
          </wa-radio>
        ))}
      </wa-radio-group>
      {draft.rows === JsonRows.INSIDE && (
        <wa-select
          className="mono-value"
          label="Array"
          value={draft.path}
          onInput={(e) => setDraft((d) => ({ ...d, path: String((e.target as WaSelect).value) }))}
        >
          <ArrayOptions arrays={file.arrays} />
          <span slot="hint">What is outside it is not in this table.</span>
        </wa-select>
      )}
      <wa-radio-group
        label="Nested objects"
        orientation="vertical"
        value={draft.levels === 0 ? "json" : "columns"}
        onInput={(e) => {
          const columns = (e.target as WaRadioGroup).value === "columns";
          setDraft((d) => ({ ...d, levels: columns ? d.levels || 1 : 0 }));
        }}
      >
        <wa-radio value="json">Stay JSON in one column</wa-radio>
        <wa-radio value="columns">Become columns</wa-radio>
        <Hint>As address.city and address.zip. An array always stays JSON.</Hint>
      </wa-radio-group>
      {draft.levels > 0 && (
        <wa-select
          className="read-as-character"
          label="Levels"
          value={String(draft.levels)}
          onInput={(e) =>
            setDraft((d) => ({ ...d, levels: Number((e.target as WaSelect).value) || 1 }))
          }
        >
          <wa-option value="1">1</wa-option>
          <wa-option value="2">2</wa-option>
          {draft.levels > 2 && draft.levels < EVERY_LEVEL && (
            <wa-option value={String(draft.levels)}>{draft.levels}</wa-option>
          )}
          <wa-option value={String(EVERY_LEVEL)}>All</wa-option>
        </wa-select>
      )}
    </ReadAsFrame>
  );
}
