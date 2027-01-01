import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faArrowUpRightFromSquare } from "@fortawesome/sharp-solid-svg-icons/faArrowUpRightFromSquare";
import { faLink } from "@fortawesome/sharp-solid-svg-icons/faLink";
import { faRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faRotateLeft";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { type KeyboardEvent, useEffect, useRef, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { ConstraintKind, type RelationDetails } from "~/gen/dbselect/v1/catalog_pb";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import type { SchemaDiagram } from "~/gen/dbselect/v1/diagram_pb";
import { can, canAlterConstraint, engineText, lacks } from "~/lib/engine";
import { typed } from "~/lib/events";
import { relationQuery } from "~/lib/session";
import { KeyDialog, type Referenced } from "~/table/key-dialog";
import { names as listOf, Suggest } from "~/table/stage-form";
import { type ColumnSpec, storedColumn } from "~/table/structure";
import { useWorkspace } from "~/workspace/context";
import {
  addColumn,
  addKey,
  type DesignedKey,
  editColumn,
  editKey,
  editNewColumn,
  nameOf,
  newColumns,
  newKeys,
  newTable,
  renameTable,
  setPrimaryKey,
} from "./design";
import { nameError, type Problem, rowId, typesDiffer } from "./fit";
import type { Mark } from "./layout";
import type { Designer } from "./use-designer";

const chips: Record<Mark, string> = {
  new: "chip chip-success",
  changed: "chip chip-highlight",
  dropped: "chip chip-danger",
};

/** Row is a column as the panel edits it. */
interface Row extends ColumnSpec {
  /** id is the row's own: a new column's, else the name the database has for it. */
  id: string;
  key: boolean;
  mark?: Mark;
}

/** TYPE_FITS is how many characters of a type its field shows beside the name; a longer one has a row to itself. */
const TYPE_FITS = 16;

/**
 * DesignPanel is the form of the box selected in the diagram: its table's name, its columns, and its foreign keys. The
 * diagram draws each change as it is typed, and nothing runs before Apply.
 */
export function DesignPanel({
  designer,
  live,
  tables,
  onOpenTable,
  onClose,
}: {
  designer: Designer;
  live: SchemaDiagram;
  /** tables are what a key may reference beside the new ones: every table of the database. */
  tables: { schema: string; name: string }[];
  onOpenTable: (name: string) => void;
  onClose: () => void;
}) {
  const { connection } = useWorkspace();
  const { schema, design, problems, selected = "", naming, drawn, actions, store } = designer;
  const { staged } = design;
  const made = newTable(staged, selected);
  const stands = live.tables.some((t) => t.name === selected);
  const relation = useQuery({
    ...relationQuery(connection.id, schema, selected),
    enabled: !made && stands,
  });
  const read = made ? undefined : relation.data?.relation;
  const box = drawn?.tables.find((t) => (t.id ?? t.name) === selected);
  const root = useRef<HTMLDivElement>(null);
  const [adding, setAdding] = useState(false);
  const ready = made !== undefined || read !== undefined;

  // Asked to name its table, the panel takes the keyboard there and has the name ready to be typed over.
  const named = useRef(0);
  useEffect(() => {
    const field = root.current?.querySelector<WaInput>(".er-panel-name");
    if (naming === named.current || !ready || !field) {
      return;
    }
    named.current = naming;
    void field.updateComplete.then(() => {
      field.focus();
      field.select();
    });
  }, [naming, ready, selected]);
  useEffect(() => {
    if (ready) {
      root.current?.querySelector(".er-problem")?.scrollIntoView({ block: "nearest" });
    }
  }, [selected, ready]);

  if (!box) {
    return null;
  }
  const words = engineText(connection.engine);
  const own = problems.filter((p) => p.table === selected);
  const dropped = box.mark === "dropped";
  const names = [
    ...live.tables.map((t) => t.name),
    ...staged.created.map((t) => t.name),
    ...[...staged.changes.values()].map((c) => c.rename),
  ].filter((name) => name !== "" && name !== box.name && name !== selected);
  const step = { table: selected, relation: read };
  const lost = staged.changes.get(selected)?.droppedConstraints;
  const dropReason = lacks(connection, Capability.DROP_TABLE);
  const renames = made !== undefined || can(connection, Capability.RENAME_TABLE);
  const references: Referenced[] = [
    ...staged.created.map((t) => ({
      schema,
      name: t.name,
      planned: {
        columns: t.columns.map((c) => c.name),
        primaryKey: t.columns.filter((c) => c.key).map((c) => c.name),
      },
    })),
    ...tables.filter((t) => t.schema !== schema || !staged.dropped.has(t.name)),
  ];

  return (
    <div
      ref={root}
      className="er-panel-form"
      onBlur={() => store.typed(schema)}
      onKeyDown={(e) => {
        if (e.key === "Escape" && !e.defaultPrevented && !adding) {
          e.stopPropagation();
          onClose();
        }
      }}
    >
      <div className="er-panel-head">
        <span className="eyebrow">Table</span>
        {box.misfit ? (
          <span className="chip chip-danger">no longer fits</span>
        ) : (
          box.mark && <span className={chips[box.mark]}>{box.mark}</span>
        )}
        <span className="er-panel-space"></span>
        {!made && stands && (
          <wa-button size="s" appearance="plain" onClick={() => onOpenTable(selected)}>
            <span slot="start">
              <FontAwesomeIcon icon={faArrowUpRightFromSquare} />
            </span>
            Open table
          </wa-button>
        )}
        <wa-button size="s" appearance="plain" className="er-panel-close" onClick={onClose}>
          <FontAwesomeIcon icon={faXmark} />
          <span className="wa-visually-hidden">Close the table's design</span>
        </wa-button>
      </div>
      <NameField
        label="Table name"
        className="er-panel-name"
        value={box.name}
        disabled={dropped || !renames || !ready}
        error={(name) => nameError(name, names, schema, "table")}
        onName={(name) =>
          actions.change({ ...step, label: `table name ${name}`, field: `${selected}:name` }, (s) =>
            renameTable(s, schema, selected, name),
          )
        }
      />
      <Problems
        of={own.filter((p) => p.column === undefined && p.key === undefined)}
        designer={designer}
      />
      {dropped ? (
        <DroppedTable designer={designer} table={selected} live={live} />
      ) : !ready ? (
        relation.error ? (
          <ErrorCallout
            title="The table could not be read"
            error={relation.error}
            onRetry={() => void relation.refetch()}
            retrying={relation.isFetching}
          />
        ) : (
          stands && <Busy>Reading {selected}…</Busy>
        )
      ) : (
        <>
          <Columns designer={designer} relation={read} problems={own} types={words.types} />
          <section className="er-panel-part" aria-label="Foreign keys">
            <h3 className="eyebrow">Foreign keys</h3>
            <ul className="er-keys">
              {(read?.constraints ?? [])
                .filter((c) => c.kind === ConstraintKind.FOREIGN_KEY)
                .map((c) => (
                  <li key={c.name} className="er-key-item" data-dropped={lost?.has(c.name)}>
                    <div className="er-key-line">
                      <FontAwesomeIcon icon={faLink} />
                      <span className="mono er-key-text">
                        {liveKeyText(live, selected, c.name) || c.definition}
                      </span>
                      {lost?.has(c.name) && <span className={chips.dropped}>dropped</span>}
                      {canAlterConstraint(connection, ConstraintKind.FOREIGN_KEY) &&
                        c.name !== "" && (
                          <RemoveButton
                            what={`key ${c.name}`}
                            removed={lost?.has(c.name) === true}
                            onRemove={() => actions.dropKey(selected, c.name, c.kind)}
                            onKeep={() => actions.keepKey(selected, c.name)}
                          />
                        )}
                    </div>
                  </li>
                ))}
              {newKeys(staged, selected)
                .filter((k) => k.kind !== ConstraintKind.PRIMARY_KEY)
                .map((k) => (
                  <NewKey
                    key={k.id}
                    designer={designer}
                    table={selected}
                    designed={k}
                    relation={read}
                    problems={own.filter((p) => p.key === k.id)}
                  />
                ))}
            </ul>
            <wa-button size="s" appearance="outlined" onClick={() => setAdding(true)}>
              <span slot="start">
                <FontAwesomeIcon icon={faLink} />
              </span>
              Add foreign key
            </wa-button>
          </section>
          <div className="er-panel-part">
            <wa-button
              size="s"
              appearance="plain"
              variant="danger"
              disabled={!made && dropReason !== ""}
              onClick={() => actions.removeTable(selected)}
            >
              <span slot="start">
                <FontAwesomeIcon icon={faTrash} />
              </span>
              {made ? "Remove table" : "Drop table"}
            </wa-button>
            {!made && dropReason !== "" && <p className="stage-note">{dropReason}</p>}
          </div>
        </>
      )}
      <p className="text-quiet er-panel-foot">Nothing changes in the database until Apply.</p>
      <KeyDialog
        open={adding}
        allowed={foreignOnly}
        columns={box.columns.filter((c) => c.mark !== "dropped").map((c) => c.name)}
        tables={references}
        onAdd={(key) =>
          actions.change(
            {
              ...step,
              label: `foreign key ${box.name}.${key.columns.join(", ")} to ${key.referencedTable}`,
            },
            (s) => addKey(s, selected, { ...key, id: store.nextId() }),
          )
        }
        onClose={() => setAdding(false)}
      />
    </div>
  );
}

const foreignOnly = [ConstraintKind.FOREIGN_KEY];

/** liveKeyText is a key the database has, as "customer_id → customers (id)". */
function liveKeyText(live: SchemaDiagram, table: string, name: string): string {
  const k = live.foreignKeys.find((key) => key.table === table && key.name === name);
  const to = k && (k.referencedSchema === "" ? "" : `${k.referencedSchema}.`) + k.referencedTable;
  return k ? `${k.columns.join(", ")} → ${to} (${k.referencedColumns.join(", ")})` : "";
}

/** Problems says what is wrong with a change, and takes back one the database outgrew. */
function Problems({ of, designer }: { of: Problem[]; designer: Designer }) {
  return of.map((p) => (
    <div key={p.message} className="er-problem">
      <p className="field-error">{p.message}</p>
      {p.misfit && p.remove && (
        <wa-button
          size="s"
          appearance="plain"
          onClick={
            () =>
            designer.actions.change({ label: "remove a change that no longer fits", table: p.table }, p.remove!) // prettier-ignore
          }
        >
          Remove this change
        </wa-button>
      )}
    </div>
  ));
}

function DroppedTable({
  designer,
  table,
  live,
}: {
  designer: Designer;
  table: string;
  live: SchemaDiagram;
}) {
  const keys = live.foreignKeys.filter(
    (k) => k.referencedSchema === "" && k.referencedTable === table && k.table !== table,
  );
  return (
    <div className="er-panel-part">
      <p>
        <strong className="mono">{table}</strong> is dropped with its rows and all of its columns,
        keys, and indexes when you apply.
      </p>
      {keys.length > 0 && (
        <>
          <p>The keys that reference it are dropped too:</p>
          <ul className="er-dropped-keys" aria-label="Dropped with it">
            {keys.map((k) => (
              <li key={`${k.table}.${k.name}`} className="chip chip-danger chip-name">
                {k.name} of {k.table}
              </li>
            ))}
          </ul>
        </>
      )}
      <wa-button size="s" appearance="outlined" onClick={() => designer.actions.keepTable(table)}>
        <span slot="start">
          <FontAwesomeIcon icon={faRotateLeft} />
        </span>
        Keep table
      </wa-button>
    </div>
  );
}

function RemoveButton({
  what,
  removed,
  disabled,
  onRemove,
  onKeep,
}: {
  what: string;
  removed: boolean;
  disabled?: boolean;
  onRemove: () => void;
  onKeep: () => void;
}) {
  return (
    <wa-button
      size="s"
      appearance="plain"
      disabled={disabled}
      onClick={removed ? onKeep : onRemove}
    >
      <FontAwesomeIcon icon={removed ? faRotateLeft : faXmark} />
      <span className="wa-visually-hidden">
        {removed ? "Keep" : "Remove"} {what}
      </span>
    </wa-button>
  );
}

/**
 * NameField edits a name the diagram draws as it is typed. One that is empty or taken stays in the field alone, with
 * why under it, and the field goes back to the last name that could be when it is left.
 */
function NameField({
  label,
  className,
  value,
  disabled,
  placeholder,
  size,
  error,
  onName,
}: {
  label: string;
  className?: string;
  value: string;
  disabled?: boolean;
  placeholder?: string;
  size?: "s";
  /** error says why a name cannot be, or nothing. */
  error: (name: string) => string;
  onName: (name: string) => void;
}) {
  const [draft, setDraft] = useState<string>();
  const wrong = draft === undefined || draft === value ? "" : error(draft);
  return (
    <div className="field">
      <wa-input
        label={label}
        className={`mono-value ${className ?? ""}`}
        size={size}
        placeholder={placeholder}
        autocomplete="off"
        spellcheck={false}
        disabled={disabled}
        value={draft ?? value}
        onInput={(e) => {
          const text = typed(e);
          setDraft(text);
          if (error(text) === "" && text.trim() !== value) {
            onName(text.trim());
          }
        }}
        onBlur={() => setDraft(undefined)}
      ></wa-input>
      {wrong !== "" && (
        <p className="field-error" role="alert">
          {wrong}
        </p>
      )}
    </div>
  );
}

function Columns({
  designer,
  relation,
  problems,
  types,
}: {
  designer: Designer;
  /** relation is the table as the database has it, or nothing for a new one. */
  relation: RelationDetails | undefined;
  problems: Problem[];
  types: readonly string[];
}) {
  const { connection } = useWorkspace();
  const { schema, design, selected = "", drawn, actions, store } = designer;
  const { staged } = design;
  const list = useRef<HTMLOListElement>(null);
  // The empty row's column has its id before it is one, so the field typed in is the same field after.
  const [blank, setBlank] = useState(() => store.nextId());
  const [active, setActive] = useState<string>();
  const box = drawn?.tables.find((t) => (t.id ?? t.name) === selected);
  const changes = staged.changes.get(selected);
  const isKey = (id: string) => box?.columns.find((c) => c.id === id)?.primaryKey === true;

  const stored: Row[] = (relation?.columns ?? []).map((c) => {
    const { rename, dropped, ...edit } = changes?.columns.get(c.name) ?? {};
    return {
      ...storedColumn(c),
      ...edit,
      name: rename ?? c.name,
      id: c.name,
      key: isKey(c.name),
      mark: dropped ? "dropped" : changes?.columns.has(c.name) ? "changed" : undefined,
    };
  });
  const rows: Row[] = [
    ...stored,
    ...newColumns(staged, selected).map(({ id, ...c }): Row => ({
      ...c,
      id: rowId({ id }),
      key: isKey(rowId({ id })),
      mark: relation ? "new" : undefined,
    })),
    {
      id: rowId({ id: blank }),
      name: "",
      dataType: "",
      nullable: true,
      defaultValue: "",
      key: false,
    },
  ];
  const tableName = nameOf(staged, selected);
  const fixed = can(connection, Capability.ALTER_COLUMN)
    ? ""
    : "This database fixes a column's type, whether it takes NULL, and its default when the table is made.";
  const keysFixed =
    relation !== undefined && !canAlterConstraint(connection, ConstraintKind.PRIMARY_KEY);

  const edit = (row: Row, patch: Partial<ColumnSpec>, field: string) => {
    const name = patch.name ?? row.name;
    const step = {
      label: `column ${tableName}.${name}`,
      table: selected,
      field: `${selected}:${row.id}:${field}`,
      relation,
    };
    if (row.id === rowId({ id: blank })) {
      const column = { id: blank, name, dataType: "", nullable: true, defaultValue: "", key: false, ...patch }; // prettier-ignore
      actions.change(step, (s) => addColumn(s, selected, column));
      setBlank(store.nextId());
      return;
    }
    const was = relation?.columns.find((c) => c.name === row.id);
    if (was) {
      const before = storedColumn(was);
      const { rename, dropped: _, ...held } = changes?.columns.get(row.id) ?? {};
      const now = { ...before, ...held, name: rename ?? before.name, ...patch };
      actions.change(step, (s) => editColumn(s, schema, selected, before, now));
      return;
    }
    const id = newColumns(staged, selected).find((c) => rowId(c) === row.id)?.id;
    if (id !== undefined) {
      actions.change(step, (s) => editNewColumn(s, schema, selected, id, patch));
    }
  };
  const setKey = (row: Row, key: boolean) => {
    const label = `primary key of ${tableName}`;
    const id = newColumns(staged, selected).find((c) => rowId(c) === row.id)?.id;
    if (!relation) {
      if (id !== undefined) {
        const patch = key ? { key, nullable: false } : { key };
        actions.change({ label, table: selected }, (s) =>
          editNewColumn(s, schema, selected, id, patch),
        );
      }
      return;
    }
    const held = rows.filter((r) => (r.id === row.id ? key : r.key)).map((r) => r.name);
    const was = relation.columns.find((c) => c.name === row.id);
    const next = store.nextId();
    actions.change({ label, table: selected, relation }, (s) => {
      const keyed = setPrimaryKey(s, relation, held, next);
      // A column of a primary key takes no NULL, which some databases want said before the key is added.
      if (!key || !row.nullable) {
        return keyed;
      }
      if (id !== undefined) {
        return editNewColumn(keyed, schema, selected, id, { nullable: false });
      }
      const { mark: _, key: __, id: ___, ...column } = row;
      return was
        ? editColumn(keyed, schema, selected, storedColumn(was), { ...storedColumn(was), ...column, nullable: false }) // prettier-ignore
        : keyed;
    });
  };

  const focusField = (row: number, field: number) =>
    list.current?.children[row]?.querySelectorAll<WaInput>("wa-input")[field]?.focus();
  const onKey = (e: KeyboardEvent<HTMLOListElement>) => {
    const field = (e.target as Element).closest("wa-input");
    const row = (e.target as Element).closest("li");
    if (e.key !== "Enter" || e.ctrlKey || e.metaKey || !field || !row) {
      return;
    }
    e.preventDefault();
    const at = [...(list.current?.children ?? [])].indexOf(row);
    if ([...row.querySelectorAll("wa-input")].indexOf(field) === 0) {
      focusField(at, 1);
    } else {
      focusField(at + 1, 0);
    }
  };
  const chosen = rows.find((r) => r.id === active);

  return (
    <fieldset className="er-panel-part">
      <legend className="eyebrow">Columns</legend>
      <ol ref={list} className="er-columns" onKeyDown={onKey}>
        {rows.map((row, i) => {
          const last = i === rows.length - 1;
          const label = last ? "new column" : row.name;
          const gone = row.mark === "dropped";
          const locked = gone || (fixed !== "" && stored.includes(row));
          const taken = rows.filter((r) => r !== row && r.name !== "").map((r) => r.name);
          const before = relation?.columns.map((c) => c.name).filter((name) => name !== row.id);
          return (
            <li
              key={row.id}
              className="er-column-row"
              data-mark={row.mark}
              data-last={last}
              onFocus={() => setActive(row.id)}
            >
              <NameField
                label={`Name of ${label}`}
                className="label-hidden"
                size="s"
                placeholder={last ? "add a column" : "name"}
                value={row.name}
                disabled={gone}
                error={(name) =>
                  last && name.trim() === ""
                    ? ""
                    : nameError(name, [...taken, ...(before ?? [])], tableName, "column")
                }
                onName={(name) => edit(row, { name }, "name")}
              />
              {!last && (
                <>
                  <wa-input
                    label={`Type of ${label}`}
                    className="mono-value label-hidden"
                    size="s"
                    data-wide={row.dataType.length > TYPE_FITS ? "" : undefined}
                    placeholder="type"
                    autocomplete="off"
                    spellcheck={false}
                    value={row.dataType}
                    disabled={locked}
                    onInput={(e) => edit(row, { dataType: typed(e) }, "type")}
                  ></wa-input>
                  <RemoveButton
                    what={`column ${row.name}`}
                    removed={gone}
                    onRemove={() => actions.removeColumn(selected, row.id)}
                    onKeep={() => relation && actions.keepColumn(relation, row.id)}
                  />
                  <div className="er-column-more">
                    <wa-input
                      label={`Default of ${label}`}
                      className="mono-value label-hidden"
                      size="s"
                      placeholder="no default"
                      autocomplete="off"
                      spellcheck={false}
                      value={row.defaultValue}
                      disabled={locked}
                      onInput={(e) => edit(row, { defaultValue: typed(e) }, "default")}
                    ></wa-input>
                    <wa-checkbox
                      size="s"
                      checked={!row.nullable}
                      disabled={locked || row.key}
                      onInput={(e) =>
                        edit(row, { nullable: !(e.target as WaCheckbox).checked }, "null")
                      }
                    >
                      Not null
                    </wa-checkbox>
                    {engineText(connection.engine).keys && (
                      <wa-checkbox
                        size="s"
                        checked={row.key}
                        disabled={gone || keysFixed}
                        onInput={(e) => setKey(row, (e.target as WaCheckbox).checked)}
                      >
                        Primary key
                      </wa-checkbox>
                    )}
                    {row.mark && <span className={chips[row.mark]}>{row.mark}</span>}
                  </div>
                </>
              )}
              <Problems of={problems.filter((p) => p.column === row.id)} designer={designer} />
            </li>
          );
        })}
      </ol>
      {chosen && chosen.id !== rows.at(-1)?.id && chosen.mark !== "dropped" && fixed === "" && (
        <Suggest
          label={`Types for ${chosen.name}`}
          words={types}
          onPick={(dataType) => {
            edit(chosen, { dataType }, "type");
            focusField(rows.indexOf(chosen), 1);
          }}
        />
      )}
      {fixed !== "" && relation && <p className="stage-note">{fixed}</p>}
      <Problems
        of={problems.filter((p) => p.column !== undefined && !rows.some((r) => r.id === p.column))}
        designer={designer}
      />
    </fieldset>
  );
}

const actionsOnDelete = [
  ["", "The database's default"],
  ["CASCADE", "Delete these rows too (CASCADE)"],
  ["SET NULL", "Set the columns to NULL (SET NULL)"],
  ["RESTRICT", "Refuse the delete (RESTRICT)"],
] as const;

/** NewKey is a key not made yet, with its fields. */
function NewKey({
  designer,
  table,
  designed: key,
  relation,
  problems,
}: {
  designer: Designer;
  table: string;
  designed: DesignedKey;
  relation: RelationDetails | undefined;
  problems: Problem[];
}) {
  const { schema, drawn, actions } = designer;
  const edge = drawn?.keys.find((k) => k.id === key.id);
  const typeOf = (box: string | undefined, name: string | undefined) =>
    drawn?.tables.find((t) => (t.id ?? t.name) === box)?.columns.find((c) => c.name === name)
      ?.dataType ?? "";
  const pair = key.columns
    .map((c, i) => [typeOf(table, c), typeOf(edge?.referencedTable, key.referencedColumns[i])])
    .find(([a = "", b = ""]) => typesDiffer(a, b));
  const to = `${key.referencedSchema === schema ? "" : `${key.referencedSchema}.`}${key.referencedTable}`; // prettier-ignore
  const foreign = key.kind === ConstraintKind.FOREIGN_KEY;
  const text = foreign
    ? `${key.columns.join(", ")} → ${to} (${key.referencedColumns.join(", ")})`
    : key.check || key.columns.join(", ");
  const set = (patch: Partial<DesignedKey>, field: string) =>
    actions.change(
      { label: `key ${text}`, table, field: `key:${key.id}:${field}`, relation },
      (s) => editKey(s, table, key.id, patch),
    );
  return (
    <li className="er-key-item" data-new="true">
      <div className="er-key-line">
        <FontAwesomeIcon icon={faLink} />
        <span className="mono er-key-text">{text}</span>
        <span className={chips.new}>new</span>
        <RemoveButton
          what={`key ${text}`}
          removed={false}
          onRemove={() => actions.removeKey(table, key.id)}
          onKeep={() => undefined}
        />
      </div>
      <Problems of={problems} designer={designer} />
      {pair && (
        <p className="er-key-types">
          <span className="chip chip-warning chip-name">
            types differ: {pair[0]}, {pair[1]}
          </span>{" "}
          The database may refuse it.
        </p>
      )}
      {foreign && (
        <div className="er-key-fields">
          <ListField
            label="Columns"
            value={key.columns}
            onList={(columns) => set({ columns }, "columns")}
          />
          <ListField
            label="Referenced columns"
            value={key.referencedColumns}
            onList={(referencedColumns) => set({ referencedColumns }, "referenced")}
          />
          <wa-select
            size="s"
            label="When the referenced row is deleted"
            value={String(actionsOnDelete.findIndex(([action]) => action === key.onDelete))}
            onInput={(e) => {
              const [onDelete] = actionsOnDelete[Number((e.target as WaSelect).value)] ?? [""];
              set({ onDelete }, "delete");
            }}
          >
            {actionsOnDelete.map(([action, says], i) => (
              <wa-option key={action} value={String(i)}>
                {says}
              </wa-option>
            ))}
          </wa-select>
          <wa-input
            size="s"
            label="Name"
            className="mono-value"
            hint="Empty for the database to choose."
            autocomplete="off"
            value={key.name}
            onInput={(e) => set({ name: typed(e).trim() }, "name")}
          ></wa-input>
        </div>
      )}
    </li>
  );
}

/** ListField is a list of columns typed in order, which keeps its commas while it is typed. */
function ListField({
  label,
  value,
  onList,
}: {
  label: string;
  value: readonly string[];
  onList: (list: string[]) => void;
}) {
  const [draft, setDraft] = useState<string>();
  return (
    <wa-input
      size="s"
      label={label}
      className="mono-value"
      autocomplete="off"
      spellcheck={false}
      value={draft ?? value.join(", ")}
      onInput={(e) => {
        setDraft(typed(e));
        onList(listOf(typed(e)));
      }}
      onBlur={() => setDraft(undefined)}
    ></wa-input>
  );
}
