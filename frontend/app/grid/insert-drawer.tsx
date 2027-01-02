import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/drawer/drawer.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type FormEvent, useEffect, useId, useMemo, useState } from "react";

import { checkJson, errorText, formatJson, type JsonError } from "~/editor/json";
import { JsonEditor } from "~/editor/json-editor";
import type { ColumnDetails, RelationDetails } from "~/gen/dbselect/v1/catalog_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { own, typed } from "~/lib/events";
import { countOf } from "~/lib/text";

type Mode = "value" | "null" | "default";

interface Field {
  mode: Mode;
  value: string;
}

/** Fields are those touched, by column. */
type Fields = ReadonlyMap<string, Field>;

/** locked is a column the database fills itself, which takes no value. */
function locked(c: ColumnDetails): boolean {
  return Boolean(c.generated) || c.identity === "always";
}

function initialMode(c: ColumnDetails): Mode {
  if (locked(c) || c.defaultValue || c.identity) {
    return "default";
  }
  return c.nullable ? "null" : "value";
}

/** fieldOf is a column's field as it was filled, or as it starts. */
function fieldOf(fields: Fields, c: ColumnDetails): Field {
  return fields.get(c.name) ?? { mode: initialMode(c), value: "" };
}

/** filled says what a column holds when the row sets no value for it. */
function filled(c: ColumnDetails, mode: Mode): string {
  if (mode === "null") {
    return "NULL";
  }
  if (c.generated) {
    return `generated: ${c.generated}`;
  }
  if (c.identity) {
    return "assigned by the identity sequence";
  }
  return c.defaultValue || "no default";
}

/**
 * InsertDrawer collects one new row, a pending change: every column is a value, NULL, or its default. Typing in a
 * column's field makes it a value, so the choice is only opened to take a value back.
 */
export function InsertDrawer({
  open,
  relation,
  onClose,
  onInsert,
}: {
  open: boolean;
  relation: RelationDetails;
  onClose: () => void;
  /** onInsert takes the columns the row sets, by name; the rest take their defaults. */
  onInsert: (values: Map<string, string | null>) => void;
}) {
  const form = useId();
  // What is filled stays as the table is read again under the drawer.
  const [fields, setFields] = useState<Fields>(new Map());
  useEffect(() => {
    if (open) {
      setFields(new Map());
    }
  }, [open]);
  const update = (c: ColumnDetails, patch: Partial<Field>) =>
    setFields((f) => new Map(f).set(c.name, { ...fieldOf(f, c), ...patch }));

  /** errors is why each JSON column's value is not JSON yet, by the column's name. */
  const errors = useMemo(() => {
    const out = new Map<string, JsonError>();
    for (const c of relation.columns) {
      const f = fieldOf(fields, c);
      const error =
        c.category === TypeCategory.JSON && f.mode === "value" ? checkJson(f.value) : null;
      if (error) {
        out.set(c.name, error);
      }
    }
    return out;
  }, [relation, fields]);

  const set = relation.columns.filter((c) => fieldOf(fields, c).mode === "value").length;
  const first = relation.columns.find((c) => initialMode(c) === "value")?.name;

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (errors.size > 0) {
      return;
    }
    const values = new Map<string, string | null>();
    for (const c of relation.columns) {
      const f = fieldOf(fields, c);
      if (f.mode !== "default") {
        values.set(c.name, f.mode === "null" ? null : f.value);
      }
    }
    onInsert(values);
    onClose();
  };

  return (
    <wa-drawer
      className="insert-drawer"
      label={`Insert into ${relation.schema}.${relation.name}`}
      placement="end"
      open={open}
      onwa-after-hide={own(onClose)}
    >
      <form id={form} className="insert-form" onSubmit={submit}>
        <p className="form-note text-quiet">
          The row is staged, not written: it joins the table's pending changes and waits for a
          commit. Type in a field to give its column a value.
        </p>
        {open &&
          relation.columns.map((c) => {
            const f = fieldOf(fields, c);
            const fixed = locked(c);
            const error = errors.get(c.name);
            const note = f.mode === "value" ? "" : filled(c, f.mode);
            const type = (value: string) => update(c, { mode: "value", value });
            return (
              <div key={c.name} className="insert-field" data-mode={f.mode}>
                <wa-select
                  className="insert-field-mode"
                  size="s"
                  value={f.mode}
                  disabled={fixed}
                  onInput={(e) => update(c, { mode: String((e.target as WaSelect).value) as Mode })}
                >
                  <span slot="label" className="insert-field-head">
                    <span className="wa-visually-hidden">How </span>
                    <span className="insert-field-name mono">{c.name}</span>
                    <span className="wa-visually-hidden"> is filled </span>
                    <span className="insert-field-type mono">{c.dataType}</span>
                    {c.primaryKey && <span className="chip">key</span>}
                    {!c.nullable && !fixed && !c.defaultValue && !c.identity && (
                      <span className="chip chip-warning">required</span>
                    )}
                  </span>
                  <wa-option value="value">Value</wa-option>
                  <wa-option value="null" disabled={!c.nullable}>
                    NULL
                  </wa-option>
                  <wa-option value="default">
                    {c.generated ? "Generated" : c.identity ? "Identity" : "Default"}
                  </wa-option>
                </wa-select>
                <div className="insert-field-fill">
                  {fixed ? (
                    <span className="mono insert-field-note">{note}</span>
                  ) : c.category === TypeCategory.JSON ? (
                    f.mode !== "value" ? (
                      <span className="mono insert-field-note">{note}</span>
                    ) : (
                      <div className="insert-field-json">
                        <JsonEditor
                          value={f.value}
                          onChange={(value) => update(c, { value })}
                          onFormat={() => update(c, { value: formatJson(f.value, "format") })}
                          wrap
                          label={`${c.name} value`}
                          error={error}
                        />
                        {error && <p className="field-error">{errorText(f.value, error)}</p>}
                      </div>
                    )
                  ) : c.category === TypeCategory.TEXT ? (
                    <wa-textarea
                      size="s"
                      rows={1}
                      resize="auto"
                      className="mono-value label-hidden insert-field-value"
                      label={`${c.name} value`}
                      value={f.mode === "value" ? f.value : ""}
                      placeholder={note}
                      autofocus={c.name === first}
                      onInput={(e) => type(typed(e))}
                    ></wa-textarea>
                  ) : (
                    <wa-input
                      size="s"
                      className="mono-value label-hidden insert-field-value"
                      label={`${c.name} value`}
                      value={f.mode === "value" ? f.value : ""}
                      placeholder={
                        note ||
                        (c.category === TypeCategory.BOOL
                          ? "true or false"
                          : c.enumLabels.join(" | "))
                      }
                      autofocus={c.name === first}
                      onInput={(e) => type(typed(e))}
                    ></wa-input>
                  )}
                </div>
              </div>
            );
          })}
      </form>
      <span slot="footer" className="insert-count text-quiet">
        {countOf(set, "column")} set of {relation.columns.length}
      </span>
      <wa-button slot="footer" appearance="plain" onClick={onClose}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        disabled={errors.size > 0}
        onClick={() => (document.getElementById(form) as HTMLFormElement | null)?.requestSubmit()}
      >
        <span slot="start">
          <FontAwesomeIcon icon={faPlus} />
        </span>
        Insert row
      </wa-button>
    </wa-drawer>
  );
}
