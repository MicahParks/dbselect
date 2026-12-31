import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useId, useState } from "react";

import { ConstraintKind } from "~/gen/dbselect/v1/catalog_pb";
import { autofocus } from "~/lib/autofocus";
import { own, typed } from "~/lib/events";
import { relationQuery } from "~/lib/session";
import { useWorkspace } from "~/workspace/context";
import type { ConstraintSpec, IndexSpec } from "./structure";
import { names, NamesField, StageForm } from "./stage-form";

/** columnsError says what is wrong with a typed list of the table's columns, or nothing. */
function columnsError(list: string[], columns: string[]): string {
  if (list.length === 0) {
    return "Name at least one column.";
  }
  const missing = list.find((name) => !columns.includes(name));
  return missing === undefined ? "" : `The table has no column ${missing}.`;
}

const kinds: [ConstraintKind, string, string][] = [
  [ConstraintKind.PRIMARY_KEY, "Primary key", "What identifies each row."],
  [ConstraintKind.UNIQUE, "Unique key", "No two rows share these values."],
  [ConstraintKind.FOREIGN_KEY, "Foreign key", "Values that must exist in another table."],
  [ConstraintKind.CHECK, "Check", "A condition every row meets."],
];

const actions = ["", "CASCADE", "SET NULL", "RESTRICT"];

/** width keeps the key and index dialogs to a form's width, and inside a phone's. */
const width = { "--width": "min(38rem, calc(100vw - 2 * var(--wa-space-s)))" };

interface KeyForm {
  kind: ConstraintKind;
  columns: string;
  references: number;
  /** referencedColumns is null until it is typed: until then it follows the referenced table's primary key. */
  referencedColumns: string | null;
  onDelete: string;
  check: string;
  name: string;
}

const blankKey: Omit<KeyForm, "kind"> = {
  columns: "",
  references: -1,
  referencedColumns: null,
  onDelete: "",
  check: "",
  name: "",
};

/** Referenced is a table a foreign key may reference. One that isn't in the database yet says its columns itself. */
export interface Referenced {
  schema: string;
  name: string;
  planned?: { columns: string[]; primaryKey: string[] };
}

/** onlyChecks is a set of kinds of checks alone, whose controls say "check" rather than "key". */
export function onlyChecks(allowed: ConstraintKind[]): boolean {
  return allowed.length > 0 && allowed.every((kind) => kind === ConstraintKind.CHECK);
}

/** KeyDialog defines a key to add of the kinds allowed: a primary key, a unique key, a foreign key, or a check. */
export function KeyDialog({
  open,
  allowed,
  columns,
  tables,
  onAdd,
  onClose,
}: {
  open: boolean;
  /** allowed are the kinds the engine adds on a table that exists, in the dialog's order. */
  allowed: ConstraintKind[];
  /** columns are the table's, as its pending changes leave them. */
  columns: string[];
  /** tables are what a foreign key may reference. */
  tables: Referenced[];
  onAdd: (key: ConstraintSpec) => void;
  onClose: () => void;
}) {
  const { connection } = useWorkspace();
  const uid = useId();
  const offered = kinds.filter(([kind]) => allowed.includes(kind));
  const first = allowed.includes(ConstraintKind.UNIQUE)
    ? ConstraintKind.UNIQUE
    : (offered[0]?.[0] ?? ConstraintKind.CHECK);
  const [form, setForm] = useState<KeyForm>({ ...blankKey, kind: first });
  const [tried, setTried] = useState(false);
  useEffect(() => {
    if (open) {
      setForm({ ...blankKey, kind: first });
      setTried(false);
    }
  }, [open, first]);
  const noun = onlyChecks(allowed) ? "check" : "key";
  const set = (patch: Partial<KeyForm>) => setForm((f) => ({ ...f, ...patch }));
  const list = names(form.columns);
  const referenced = tables[form.references];
  const foreign = form.kind === ConstraintKind.FOREIGN_KEY;
  const check = form.kind === ConstraintKind.CHECK;
  const target = useQuery({
    ...relationQuery(connection.id, referenced?.schema ?? "", referenced?.name ?? ""),
    enabled: open && foreign && referenced !== undefined && !referenced.planned,
  });
  const theirs = referenced?.planned ?? {
    columns: (target.data?.relation?.columns ?? []).map((c) => c.name),
    primaryKey: target.data?.relation?.primaryKey ?? [],
  };
  const referencedColumns = form.referencedColumns ?? theirs.primaryKey.join(", ");
  const referencedList = names(referencedColumns);

  const errors = {
    check: check && form.check.trim() === "" ? "A check needs its condition." : "",
    columns: check ? "" : columnsError(list, columns),
    references: foreign && referenced === undefined ? "Pick the table the key references." : "",
    referencedColumns:
      foreign && referencedList.length !== Math.max(list.length, 1)
        ? `As many as the key's columns: ${Math.max(list.length, 1)}, in their order.`
        : "",
  };
  const ready = Object.values(errors).every((error) => error === "");
  const say = (error: string) => tried && error !== "" && <p className="field-error">{error}</p>;

  return (
    <wa-dialog
      label={`Add a ${noun}`}
      open={open}
      light-dismiss
      onwa-after-hide={own(onClose)}
      style={width}
    >
      <StageForm
        label={`Add ${noun}`}
        onClose={onClose}
        onSubmit={() => {
          setTried(true);
          if (!ready) {
            return;
          }
          onAdd({
            name: form.name.trim(),
            kind: form.kind,
            columns: check ? [] : list,
            referencedSchema: foreign ? (referenced?.schema ?? "") : "",
            referencedTable: foreign ? (referenced?.name ?? "") : "",
            referencedColumns: foreign ? referencedList : [],
            onDelete: foreign ? form.onDelete : "",
            check: check ? form.check.trim() : "",
          });
          onClose();
        }}
      >
        <div className="field">
          <span id={`${uid}kind`} className="field-label">
            Kind
          </span>
          <div className="kind-tiles" role="radiogroup" aria-labelledby={`${uid}kind`}>
            {offered.map(([kind, label, detail]) => (
              <label key={kind} className="kind-tile">
                <input
                  type="radio"
                  name={`${uid}kind`}
                  className="wa-visually-hidden"
                  checked={form.kind === kind}
                  onChange={() => set({ kind })}
                />
                <span className="kind-tile-name">{label}</span>
                <span className="kind-tile-detail">{detail}</span>
              </label>
            ))}
          </div>
        </div>
        {check ? (
          <div className="field">
            <wa-textarea
              label="Condition"
              className="mono-value"
              hint="What every row must satisfy, as qty >= 0."
              rows={2}
              resize="auto"
              ref={autofocus}
              value={form.check}
              onInput={(e) => set({ check: typed(e) })}
            ></wa-textarea>
            {say(errors.check)}
          </div>
        ) : (
          <NamesField
            label="Columns"
            hint="In order, separated by commas."
            suggest="The table has"
            value={form.columns}
            columns={columns}
            error={tried ? errors.columns : ""}
            autoFocus
            onChange={(value) => set({ columns: value })}
          />
        )}
        {foreign && (
          <>
            <div className="field">
              <wa-select
                label="References"
                value={form.references < 0 ? "" : String(form.references)}
                placeholder="A table"
                onInput={(e) =>
                  set({
                    references: Number((e.target as WaSelect).value),
                    referencedColumns: null,
                  })
                }
              >
                {tables.map((table, i) => (
                  <wa-option key={`${table.schema}.${table.name}`} value={String(i)}>
                    {table.schema}.{table.name}
                  </wa-option>
                ))}
              </wa-select>
              {say(errors.references)}
            </div>
            <NamesField
              label="Referenced columns"
              hint="As many as the key's columns, in their order. A table's primary key where it has one."
              suggest={referenced ? `${referenced.name} has` : ""}
              value={referencedColumns}
              columns={theirs.columns}
              error={tried ? errors.referencedColumns : ""}
              onChange={(value) => set({ referencedColumns: value })}
            />
            <wa-select
              label="When the referenced row is deleted"
              value={String(actions.indexOf(form.onDelete))}
              onInput={(e) =>
                set({ onDelete: actions[Number((e.target as WaSelect).value)] ?? "" })
              }
            >
              <wa-option value="0">The database's default</wa-option>
              <wa-option value="1">Delete these rows too (CASCADE)</wa-option>
              <wa-option value="2">Set the columns to NULL (SET NULL)</wa-option>
              <wa-option value="3">Refuse the delete (RESTRICT)</wa-option>
            </wa-select>
          </>
        )}
        <wa-input
          label="Name"
          className="mono-value"
          hint="Empty for the database to choose."
          value={form.name}
          onInput={(e) => set({ name: typed(e) })}
        ></wa-input>
      </StageForm>
    </wa-dialog>
  );
}

/** IndexDialog defines an index to add. */
export function IndexDialog({
  open,
  columns,
  onAdd,
  onClose,
}: {
  open: boolean;
  columns: string[];
  onAdd: (index: IndexSpec) => void;
  onClose: () => void;
}) {
  const [text, setText] = useState("");
  const [unique, setUnique] = useState(false);
  const [name, setName] = useState("");
  const [tried, setTried] = useState(false);
  useEffect(() => {
    if (open) {
      setText("");
      setUnique(false);
      setName("");
      setTried(false);
    }
  }, [open]);
  const list = names(text);
  const error = columnsError(list, columns);

  return (
    <wa-dialog
      label="Add an index"
      open={open}
      light-dismiss
      onwa-after-hide={own(onClose)}
      style={width}
    >
      <StageForm
        label="Add index"
        onClose={onClose}
        onSubmit={() => {
          setTried(true);
          if (error === "") {
            onAdd({ name: name.trim(), columns: list, unique });
            onClose();
          }
        }}
      >
        <NamesField
          label="Columns"
          hint="In order, separated by commas: the first is what the index finds rows by."
          suggest="The table has"
          value={text}
          columns={columns}
          error={tried ? error : ""}
          autoFocus
          onChange={setText}
        />
        <wa-switch checked={unique} onInput={(e) => setUnique((e.target as WaSwitch).checked)}>
          Unique
          <span slot="hint">No two rows may share these columns' values.</span>
        </wa-switch>
        <wa-input
          label="Name"
          className="mono-value"
          hint="Empty for one made of the table's and the columns' names."
          value={name}
          onInput={(e) => setName(typed(e))}
        ></wa-input>
      </StageForm>
    </wa-dialog>
  );
}
