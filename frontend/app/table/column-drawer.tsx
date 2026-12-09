import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/drawer/drawer.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faLock } from "@fortawesome/sharp-solid-svg-icons/faLock";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useEffect, useState } from "react";

import { autofocus } from "~/lib/autofocus";
import { own, typed } from "~/lib/events";
import type { ColumnSpec, StoredColumn } from "./structure";
import { StageForm, Suggest } from "./stage-form";

/** ColumnTarget is the column a drawer edits: a new one, one that is pending, or one the table has. */
export type ColumnTarget =
  | { kind: "new" }
  | { kind: "pending"; id: number; column: ColumnSpec }
  | { kind: "stored"; name: string; column: StoredColumn };

const blank: StoredColumn = {
  name: "",
  dataType: "",
  nullable: true,
  defaultValue: "",
  comment: "",
};

/**
 * ColumnDrawer defines a column: its name, its type as the database takes it, whether it takes NULL, its default,
 * and where the connection sets comments, a stored column's comment.
 */
export function ColumnDrawer({
  target,
  table,
  types,
  fixed,
  comments,
  taken,
  onSave,
  onClose,
}: {
  target: ColumnTarget | null;
  table: string;
  /** types are the engine's common types, offered under the type. */
  types: readonly string[];
  /** fixed says why a stored column's type, nullability, and default cannot change, or nothing. */
  fixed: string;
  /** comments is a connection that sets a column's comment. */
  comments: boolean;
  /** taken are the table's column names as its pending changes leave them. */
  taken: string[];
  onSave: (column: StoredColumn) => void;
  onClose: () => void;
}) {
  const [column, setColumn] = useState(blank);
  const [tried, setTried] = useState(false);
  useEffect(() => {
    if (target) {
      setColumn(target.kind === "new" ? blank : { ...blank, ...target.column });
      setTried(false);
    }
  }, [target]);
  const stored = target?.kind === "stored";
  const locked = stored && fixed !== "";
  const set = (patch: Partial<StoredColumn>) => setColumn((c) => ({ ...c, ...patch }));
  const name = column.name.trim();
  const current = target && target.kind !== "new" ? target.column.name : "";
  const nameError = name === "" ? "A column needs a name." : "";
  const typeError =
    column.dataType.trim() === "" ? "A column needs a type, as the database writes it." : "";
  const twice = name !== "" && name !== current && taken.includes(name);

  return (
    <wa-drawer
      label={stored ? `Column ${target.name} of ${table}` : `New column of ${table}`}
      placement="end"
      open={target !== null}
      onwa-after-hide={own(onClose)}
    >
      <StageForm
        label={stored ? "Save column" : "Add column"}
        onClose={onClose}
        onSubmit={() => {
          setTried(true);
          if (nameError === "" && typeError === "") {
            onSave({
              ...column,
              name,
              dataType: column.dataType.trim(),
              defaultValue: column.defaultValue.trim(),
            });
            onClose();
          }
        }}
      >
        <div className="field">
          <wa-input
            label="Name"
            className="mono-value"
            ref={autofocus}
            value={column.name}
            onInput={(e) => set({ name: typed(e) })}
          ></wa-input>
          {tried && nameError !== "" && <p className="field-error">{nameError}</p>}
          {twice && (
            <p className="field-warning">
              The table has a column named <span className="mono">{name}</span>: the database will
              refuse a second.
            </p>
          )}
        </div>
        {locked && (
          <wa-callout variant="neutral">
            <span slot="icon">
              <FontAwesomeIcon icon={faLock} />
            </span>
            {fixed}
          </wa-callout>
        )}
        <div className="field">
          <wa-input
            label="Type"
            className="mono-value"
            hint="As the database takes it."
            value={column.dataType}
            disabled={locked}
            onInput={(e) => set({ dataType: typed(e) })}
          ></wa-input>
          {tried && typeError !== "" && <p className="field-error">{typeError}</p>}
          <Suggest
            label="Common"
            words={types}
            disabled={locked}
            onPick={(dataType) => set({ dataType })}
          />
        </div>
        <wa-switch
          checked={column.nullable}
          disabled={locked}
          onInput={(e) => set({ nullable: (e.target as WaSwitch).checked })}
        >
          Takes NULL
        </wa-switch>
        <wa-input
          label="Default"
          className="mono-value"
          hint="An expression as the database takes it, as 0, 'new', or now(). Empty for none."
          value={column.defaultValue}
          disabled={locked}
          onInput={(e) => set({ defaultValue: typed(e) })}
        ></wa-input>
        {comments && stored && (
          <wa-textarea
            label="Comment"
            rows={2}
            resize="auto"
            hint="Empty drops the comment."
            value={column.comment}
            onInput={(e) => set({ comment: typed(e) })}
          ></wa-textarea>
        )}
        <p className="stage-note">
          Nothing runs yet: the change waits with the table's others until Apply.
        </p>
      </StageForm>
    </wa-drawer>
  );
}
