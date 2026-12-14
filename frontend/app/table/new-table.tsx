import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { type KeyboardEvent, useEffect, useId, useRef, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import { client } from "~/lib/api";
import { autofocus } from "~/lib/autofocus";
import { engineText } from "~/lib/engine";
import { own, typed } from "~/lib/events";
import { invalidateCatalog } from "~/lib/session";
import { useConfirmedWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import { CreateFold } from "./create-fold";
import { defaultsReason, keyReason, optionValues, type OptionInputs } from "./create-options";
import { SqlText } from "./sql-text";
import { Suggest } from "./stage-form";
import type { ColumnSpec } from "./structure";

interface NewColumn extends ColumnSpec {
  id: number;
  key: boolean;
}

/**
 * NewTableDialog defines a table to create: its schema, its name, its columns, its primary key on an engine
 * that has keys, and the options its engine declares. The statement it will run is under the form as it is typed.
 */
export function NewTableDialog({
  open,
  schemas,
  onCreated,
  onClose,
}: {
  open: boolean;
  /** schemas are where a table can be made, the connection's own first. */
  schemas: string[];
  onCreated: (schema: string, name: string) => void;
  onClose: () => void;
}) {
  const { connection, traits } = useWorkspace();
  const words = engineText(connection.engine);
  const declared = traits?.createOptions ?? [];
  const createId = useId();
  const body = useRef<HTMLDivElement>(null);
  const [schema, setSchema] = useState(0);
  const [name, setName] = useState("");
  const [columns, setColumns] = useState<NewColumn[]>([]);
  const [lastId, setLastId] = useState(1);
  const [active, setActive] = useState(1);
  const [inputs, setInputs] = useState<OptionInputs>(new Map());
  const [optionsOpen, setOptionsOpen] = useState(false);
  const [opened, setOpened] = useState(0);
  useEffect(() => {
    if (open) {
      setSchema(0);
      setName("");
      setInputs(new Map());
      setOptionsOpen(false);
      setOpened((n) => n + 1);
      setColumns([
        { id: 1, name: "id", dataType: words.idType, nullable: words.notNull === false, defaultValue: "", key: words.keys }, // prettier-ignore
      ]);
      setLastId(1);
      setActive(1);
    }
  }, [open, words.idType, words.keys, words.notNull]);
  const set = (id: number, patch: Partial<NewColumn>) =>
    setColumns((all) => all.map((c) => (c.id === id ? { ...c, ...patch } : c)));
  const setInput = (id: string, value: string | readonly number[]) =>
    setInputs((held) => new Map(held).set(id, value));
  const focusColumn = (id: number, field = 0) =>
    requestAnimationFrame(() =>
      body.current
        ?.querySelectorAll<WaInput>(`[data-column="${id}"] wa-input`)
        .item(field)
        ?.focus(),
    );
  const addColumn = () => {
    const id = lastId + 1;
    setColumns((all) => [
      ...all,
      { id, name: "", dataType: "", nullable: true, defaultValue: "", key: false },
    ]);
    setLastId(id);
    setActive(id);
    focusColumn(id);
  };
  const noDefaults = defaultsReason(declared, inputs);
  const keyed = columns.some((c) => c.key);
  const needsKey = keyReason(declared, inputs, keyed);

  const request = {
    connectionId: connection.id,
    schema: schemas[schema] ?? "",
    name: name.trim(),
    table: {
      columns: columns.map(({ id: _, key: __, ...c }) => ({
        ...c,
        name: c.name.trim(),
        dataType: c.dataType.trim(),
        defaultValue: noDefaults === "" ? c.defaultValue.trim() : "",
      })),
      primaryKey: columns.filter((c) => c.key).map((c) => c.name.trim()),
      options: optionValues(declared, inputs, columns),
    },
  };
  const missing = [
    ...(request.name === "" ? ["Name the table."] : []),
    ...request.table.columns.flatMap((c, i) => {
      const lacks = [c.name === "" ? "a name" : "", c.dataType === "" ? "a type" : ""].filter(
        Boolean,
      );
      return lacks.length > 0 ? [`Column ${i + 1} needs ${lacks.join(" and ")}.`] : [];
    }),
    ...(needsKey !== "" ? [needsKey] : []),
  ];
  const ready = missing.length === 0;
  const shown = useQuery({
    queryKey: ["plan", "new table", request],
    queryFn: ({ signal }) => client.createTable({ ...request, validateOnly: true }, { signal }),
    enabled: open && ready,
    gcTime: 0,
    placeholderData: (before) => before,
  });
  const statement = shown.data?.statements.join("\n");
  const create = useMutation({
    mutationFn: () => client.createTable(request),
    onSuccess: async () => {
      notify(`Created ${request.schema}.${request.name}`);
      await invalidateCatalog(connection.id);
      onCreated(request.schema, request.name);
      onClose();
    },
  });
  const reset = create.reset;
  useEffect(() => {
    if (open) {
      reset();
    }
  }, [open, reset]);
  const confirmed = useConfirmedWrite();
  const submit = () => {
    if (ready && !create.isPending) {
      confirmed({
        title: `Create ${request.schema}.${request.name}`,
        confirmLabel: "Create table",
        lead: "This will run:",
        statements: async (signal) =>
          (await client.createTable({ ...request, validateOnly: true }, { signal })).statements,
        run: () => create.mutate(),
      });
    }
  };
  const onKey = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key !== "Enter" || event.shiftKey || event.altKey) {
      return;
    }
    if (event.ctrlKey || event.metaKey) {
      event.preventDefault();
      submit();
      return;
    }
    const row = (event.target as HTMLElement).closest<HTMLElement>("[data-column]");
    const field = (event.target as HTMLElement).closest("wa-input");
    if (!row || !field) {
      return;
    }
    event.preventDefault();
    const at = columns.findIndex((c) => String(c.id) === row.dataset.column);
    const next = columns[at + 1];
    if (next) {
      focusColumn(next.id, [...row.querySelectorAll("wa-input")].indexOf(field));
    } else {
      addColumn();
    }
  };
  const activeAt = columns.findIndex((c) => c.id === active);
  const activeColumn = columns[activeAt];

  return (
    <wa-dialog
      label="New table"
      className="new-table"
      open={open}
      light-dismiss={!create.isPending}
      onwa-after-hide={own(onClose)}
    >
      <div ref={body} className="new-table-form" data-busy={create.isPending} onKeyDown={onKey}>
        <div className="new-table-name">
          {schemas.length > 1 && (
            <wa-select
              label="Schema"
              value={String(schema)}
              onInput={(e) => setSchema(Number((e.target as WaSelect).value))}
            >
              {schemas.map((s, i) => (
                <wa-option key={s} value={String(i)}>
                  {s}
                </wa-option>
              ))}
            </wa-select>
          )}
          <wa-input
            label="Table name"
            className="mono-value"
            ref={autofocus}
            value={name}
            onInput={(e) => setName(typed(e))}
          ></wa-input>
        </div>
        <fieldset className="new-table-part">
          <legend className="eyebrow">Columns</legend>
          <ol className="new-columns">
            {columns.map((c, i) => (
              <li
                key={c.id}
                className="new-column"
                data-column={c.id}
                data-active={c.id === active}
                onFocus={() => setActive(c.id)}
              >
                <span className="new-column-number" aria-hidden="true">
                  {i + 1}
                </span>
                <wa-input
                  label={i === 0 ? "Name" : `Name of column ${i + 1}`}
                  className={i === 0 ? "mono-value" : "mono-value label-hidden"}
                  size="s"
                  placeholder="name"
                  value={c.name}
                  onInput={(e) => set(c.id, { name: typed(e) })}
                ></wa-input>
                <wa-input
                  label={i === 0 ? "Type" : `Type of column ${i + 1}`}
                  className={i === 0 ? "mono-value" : "mono-value label-hidden"}
                  size="s"
                  placeholder="type"
                  value={c.dataType}
                  onInput={(e) => set(c.id, { dataType: typed(e) })}
                ></wa-input>
                <wa-input
                  label={i === 0 ? "Default" : `Default of column ${i + 1}`}
                  className={i === 0 ? "mono-value" : "mono-value label-hidden"}
                  size="s"
                  placeholder={noDefaults === "" ? "none" : "not taken"}
                  value={noDefaults === "" ? c.defaultValue : ""}
                  disabled={noDefaults !== ""}
                  onInput={(e) => set(c.id, { defaultValue: typed(e) })}
                ></wa-input>
                <span className="new-column-flags">
                  <wa-checkbox
                    size="s"
                    checked={c.nullable}
                    disabled={c.key}
                    onInput={(e) => set(c.id, { nullable: (e.target as WaCheckbox).checked })}
                  >
                    NULL
                  </wa-checkbox>
                  {words.keys && (
                    <wa-checkbox
                      size="s"
                      checked={c.key}
                      onInput={(e) => {
                        const key = (e.target as WaCheckbox).checked;
                        set(c.id, key ? { key, nullable: false } : { key });
                      }}
                    >
                      Key
                    </wa-checkbox>
                  )}
                  <wa-button
                    size="s"
                    appearance="plain"
                    disabled={columns.length === 1}
                    onClick={() => {
                      setColumns((all) => all.filter((other) => other.id !== c.id));
                      if (c.id === active) {
                        setActive(columns[i === 0 ? 1 : i - 1]?.id ?? 0);
                      }
                    }}
                  >
                    <FontAwesomeIcon icon={faXmark} />
                    <span className="wa-visually-hidden">Remove column {i + 1}</span>
                  </wa-button>
                </span>
              </li>
            ))}
          </ol>
          <div className="new-table-foot">
            <wa-button size="s" appearance="outlined" onClick={addColumn}>
              <span slot="start">
                <FontAwesomeIcon icon={faPlus} />
              </span>
              Add column
            </wa-button>
            <span className="stage-note">
              <kbd>Enter</kbd> in a column goes to the next, or adds one. <kbd>Ctrl</kbd>{" "}
              <kbd>Enter</kbd> creates the table.
            </span>
          </div>
          {activeColumn && (
            <Suggest
              label={`Types for ${activeColumn.name.trim() || `column ${activeAt + 1}`}`}
              words={words.types}
              onPick={(dataType) => {
                set(activeColumn.id, { dataType });
                focusColumn(activeColumn.id, 1);
              }}
            />
          )}
          <p className="stage-note">
            A type and a default are written as the database takes them.
            {noDefaults !== "" && ` ${noDefaults}`}
          </p>
        </fieldset>
        {declared.length > 0 && (
          <CreateFold
            options={declared}
            inputs={inputs}
            columns={columns}
            open={optionsOpen}
            generation={opened}
            onToggle={setOptionsOpen}
            onChange={setInput}
          />
        )}
        <div className="statement-panel" data-busy={ready && shown.isFetching}>
          <div className="statement-panel-head">
            <span className="eyebrow">The statement</span>
            {ready && statement !== undefined && !shown.error && (
              <wa-copy-button value={statement} copy-label="Copy"></wa-copy-button>
            )}
          </div>
          {!ready ? (
            <div className="statement-waits">
              It is written here as you type, once the table is whole:
              <ul>
                {missing.map((what) => (
                  <li key={what}>{what}</li>
                ))}
              </ul>
            </div>
          ) : shown.error ? (
            <ErrorCallout title="The statement could not be written" error={shown.error} />
          ) : (
            <SqlText text={statement ?? "…"} label="Statement" />
          )}
          {create.error && <ErrorCallout title="The table was not created" error={create.error} />}
        </div>
      </div>
      <wa-button slot="footer" appearance="plain" onClick={onClose} disabled={create.isPending}>
        Cancel
      </wa-button>
      <wa-button
        id={createId}
        slot="footer"
        variant="brand"
        disabled={!ready}
        loading={create.isPending}
        onClick={submit}
      >
        Create table
      </wa-button>
      {!ready && (
        <wa-tooltip slot="footer" for={createId}>
          {missing[0]}
        </wa-tooltip>
      )}
    </wa-dialog>
  );
}
