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
import { faFileImport } from "@fortawesome/sharp-solid-svg-icons/faFileImport";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { type KeyboardEvent, useCallback, useEffect, useId, useRef, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { client, errorMessage, parquetRefusalOf, unheard } from "~/lib/api";
import { autofocus } from "~/lib/autofocus";
import { can, engineText } from "~/lib/engine";
import { own, typed } from "~/lib/events";
import { invalidateCatalog } from "~/lib/session";
import { countOf, formatBytes, formatCount } from "~/lib/text";
import { useConfirmedWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import { CreateFold } from "./create-fold";
import { defaultsReason, keyReason, optionValues, type OptionInputs } from "./create-options";
import { cutText, tableName, type Mapping } from "./import/model";
import { parquetTypes } from "./import/parquet-types";
import { foundIn, ParquetChips, refusedAfter } from "./import/parquet-view";
import { ImportProgress } from "./import/parts";
import { ImportFailed, importIntoNew } from "./import/run";
import { FirstRows, TableFileFields, useTableFile, type TableFile } from "./import/table-file";
import { columnTypes, typesColumns } from "./import/types";
import { SqlText } from "./sql-text";
import { Suggest } from "./stage-form";
import type { ColumnSpec } from "./structure";

interface NewColumn extends ColumnSpec {
  id: number;
  key: boolean;
  /** source is the column of the file that fills it, by its place, where one does. */
  source?: number;
  /** zoneDropped is a type the file gave it that keeps no zone, where the file's values have one. */
  zoneDropped?: string;
}

/**
 * NewTableDialog defines a table to create: its schema, its name, its columns, its primary key on an engine
 * that has keys, and the options its engine declares. The statement it will run is under the form as it is typed.
 * From a file, the columns are the file's, each of a type that holds every value of it, and the table is made and
 * the file imported into it as one: where the import fails, the table is dropped.
 */
export function NewTableDialog({
  open,
  file: startsFromFile,
  schemas,
  onCreated,
  onClose,
}: {
  open: boolean;
  /** file opens the dialog at the file its columns come from. */
  file: boolean;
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
  const [fromFile, setFromFile] = useState(false);
  const [emptyIsNull, setEmptyIsNull] = useState(true);
  const [sent, setSent] = useState(0);
  const stop = useRef<AbortController | null>(null);
  const outcome = useRef<HTMLDivElement>(null);
  const suggested = useRef("");

  const blank = useCallback(() => {
    setColumns([
      { id: 1, name: "id", dataType: words.idType, nullable: words.notNull === false, defaultValue: "", key: words.keys }, // prettier-ignore
    ]);
    setLastId(1);
    setActive(1);
  }, [words.idType, words.keys, words.notNull]);
  const typesOf = ({ found }: TableFile, empty: boolean) =>
    columnTypes(connection.engine, found.values, found.count, empty);
  const source = useTableFile(true, (read) => {
    const { parquet } = read.found;
    const given = parquet && parquetTypes(connection.engine, parquet.columns);
    const types = given?.map((t) => t.dataType) ?? typesOf(read, emptyIsNull);
    setColumns(
      read.found.sources.map((name, i) => ({
        id: i + 1,
        name,
        dataType: types[i] ?? "",
        nullable: parquet?.columns[i]?.required !== true,
        defaultValue: "",
        key: false,
        source: i,
        zoneDropped: given?.[i]?.zoneDropped,
      })),
    );
    setLastId(read.found.sources.length);
    setActive(1);
    const next = tableName(read.file.name);
    const last = suggested.current;
    suggested.current = next;
    setName((now) => (now.trim() === "" || now === last ? next : now));
  });
  const { read, clear } = source;
  const parquet = read?.found.parquet;
  // A type the customer has written stays: only one the file gave follows what an empty field is.
  const setEmpty = (empty: boolean) => {
    setEmptyIsNull(empty);
    if (read) {
      const [before, after] = [typesOf(read, emptyIsNull), typesOf(read, empty)];
      setColumns((all) =>
        all.map((c) =>
          c.source !== undefined && c.dataType === before[c.source]
            ? { ...c, dataType: after[c.source] ?? "" }
            : c,
        ),
      );
    }
  };
  useEffect(() => {
    if (open) {
      setSchema(0);
      setName("");
      setInputs(new Map());
      setOptionsOpen(false);
      setOpened((n) => n + 1);
      setFromFile(startsFromFile);
      setEmptyIsNull(true);
      suggested.current = "";
      clear();
      blank();
    }
  }, [open, startsFromFile, clear, blank]);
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
  const canImport = can(connection, Capability.IMPORT) && typesColumns(connection.engine);
  const noDefaults = defaultsReason(declared, inputs);
  const keyed = columns.some((c) => c.key);
  const needsKey = keyReason(declared, inputs, keyed);

  const request = {
    connectionId: connection.id,
    schema: schemas[schema] ?? "",
    name: name.trim(),
    table: {
      columns: columns.map(({ id: _, key: __, source: ___, zoneDropped: ____, ...c }) => ({
        ...c,
        name: c.name.trim(),
        dataType: c.dataType.trim(),
        defaultValue: noDefaults === "" ? c.defaultValue.trim() : "",
      })),
      primaryKey: columns.filter((c) => c.key).map((c) => c.name.trim()),
      options: optionValues(declared, inputs, columns),
    },
  };
  const mapping: Mapping = (read?.found.sources ?? []).map((from, i) => ({
    source: from,
    column: columns.find((c) => c.source === i)?.name.trim() ?? null,
  }));
  const awaited = !fromFile
    ? ""
    : source.pending
      ? "The file is still being read."
      : !read
        ? "Choose a file."
        : read.found.count === 0
          ? "The file holds no rows."
          : mapping.every((m) => m.column === null)
            ? "Keep at least one of the file's columns."
            : "";
  const missing = [
    ...(awaited !== "" ? [awaited] : []),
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
    mutationFn: async () => {
      const make = () => client.createTable(request);
      if (!read) {
        await make();
        return undefined;
      }
      stop.current = new AbortController();
      setSent(0);
      return importIntoNew(
        {
          connectionId: connection.id,
          schema: request.schema,
          name: request.name,
          file: read.file,
          layout: read.layout,
          parquet: read.found.parquet,
          sources: read.found.sources,
          mapping,
          emptyIsNull,
        },
        make,
        stop.current.signal,
        setSent,
      );
    },
    onSuccess: async (imported) => {
      const made = `${request.schema}.${request.name}`;
      if (!imported) {
        notify(`Created ${made}`);
      } else {
        const { rows, cut } = imported;
        const created = `Created ${made} with ${formatCount(rows)} ${rows === 1n ? "row" : "rows"}`;
        if (cut.length === 0) {
          notify(created);
        } else {
          notify(
            `${created}. Some values were cut. ${cut.map(cutText).join("; ")}`,
            "warning",
            30_000,
          );
        }
      }
      await invalidateCatalog(connection.id);
      onCreated(request.schema, request.name);
      onClose();
    },
    onError: (error) => {
      if (!(error instanceof ImportFailed)) {
        return;
      }
      if (error.kept !== undefined) {
        void invalidateCatalog(connection.id);
        notify(
          `${request.schema}.${request.name} is still there: ${errorMessage(error.kept)}`,
          "danger",
          10_000,
        );
      } else if (stop.current?.signal.aborted) {
        notify("Cancelled: the new table was dropped, and nothing was imported");
      }
    },
  });
  const reset = create.reset;
  useEffect(() => {
    if (open) {
      reset();
    }
  }, [open, reset]);
  // What came of the import is drawn under the form: it is brought into sight.
  const { isPending: making, isError: failed } = create;
  useEffect(() => {
    if (making || failed) {
      outcome.current?.scrollIntoView({ block: "nearest" });
    }
  }, [making, failed]);
  const close = () => {
    stop.current?.abort();
    clear();
    onClose();
  };
  const action = fromFile ? "Create and import" : "Create table";
  const imported = create.error instanceof ImportFailed ? create.error : undefined;
  const refusal = parquetRefusalOf(imported?.cause);
  const confirmed = useConfirmedWrite();
  const submit = () => {
    if (ready && !create.isPending) {
      confirmed({
        title: `Create ${request.schema}.${request.name}`,
        confirmLabel: action,
        lead: read
          ? `This makes the table, then inserts the ${countOf(read.found.count, "row")} of ${read.file.name} into it:`
          : "This will run:",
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
      label={fromFile ? "New table from a file" : "New table"}
      className="new-table"
      open={open}
      light-dismiss={!create.isPending}
      onwa-after-hide={own(close)}
    >
      <div
        ref={body}
        className="new-table-form"
        data-file={fromFile}
        data-busy={create.isPending}
        onKeyDown={onKey}
      >
        {fromFile && (
          <div className="new-table-part" key={opened}>
            <TableFileFields
              source={source}
              why="so each column's type holds every value"
              parquet={(file) =>
                `Reading all ${formatBytes(file.size)} of ${file.name}: its types are the file's own.`
              }
              emptyIsNull={emptyIsNull}
              disabled={create.isPending}
              onClear={() => {
                clear();
                blank();
              }}
              onEmptyIsNull={setEmpty}
            />
          </div>
        )}
        {/* From a file, there is nothing to write until it is read. */}
        {(!fromFile || read) && (
          <>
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
              {parquet && (
                <p className="form-note text-quiet">
                  Each type below is the one the file gives. Change any before the table is made.
                </p>
              )}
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
                      {c.source !== undefined && parquet?.columns[c.source] && (
                        <span className="new-column-chips">
                          <ParquetChips column={parquet.columns[c.source]!} />
                          {c.zoneDropped !== undefined && c.dataType === c.zoneDropped && (
                            <span
                              className="chip chip-warning"
                              title={`${words.name}'s ${c.zoneDropped} keeps no zone: each value is written as UTC.`}
                            >
                              zone dropped
                            </span>
                          )}
                        </span>
                      )}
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
                {!fromFile && canImport && (
                  <wa-button size="s" appearance="outlined" onClick={() => setFromFile(true)}>
                    <span slot="start">
                      <FontAwesomeIcon icon={faFileImport} />
                    </span>
                    Columns from a file
                  </wa-button>
                )}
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
                {read &&
                  `Each type holds every value of the file's ${countOf(read.found.count, "row")}. Remove a column to leave it out. `}
                A type and a default are written as the database takes them.
                {noDefaults !== "" && ` ${noDefaults}`}
              </p>
            </fieldset>
            {read && <FirstRows read={read} mapping={mapping} emptyIsNull={emptyIsNull} />}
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
              <div ref={outcome} className="import-outcome">
                {create.isPending && read && (
                  <ImportProgress every={read.found.count} sent={sent} />
                )}
                {create.error && !imported && (
                  <ErrorCallout
                    title={
                      unheard(create.error)
                        ? "Whether the table was created is not known"
                        : "The table was not created"
                    }
                    error={create.error}
                  />
                )}
                {imported && (
                  <ErrorCallout
                    title="Nothing was imported"
                    error={refusal ? foundIn(refusal) : imported.cause}
                  >
                    <span>
                      {refusal && refusedAfter(refusal) !== "" && `${refusedAfter(refusal)} `}
                      {imported.kept === undefined
                        ? "The new table was dropped. Change a column or its type and create it again."
                        : `The new table could not be dropped, so it is still there: ${errorMessage(imported.kept)}`}
                    </span>
                  </ErrorCallout>
                )}
              </div>
            </div>
          </>
        )}
      </div>
      <wa-button
        slot="footer"
        appearance="plain"
        onClick={close}
        disabled={create.isPending && !read}
      >
        {create.isPending && read ? "Cancel the import" : "Cancel"}
      </wa-button>
      <wa-button
        id={createId}
        slot="footer"
        variant="brand"
        disabled={!ready}
        loading={create.isPending}
        onClick={submit}
      >
        {action}
      </wa-button>
      {!ready && (
        <wa-tooltip slot="footer" for={createId}>
          {missing[0]}
        </wa-tooltip>
      )}
    </wa-dialog>
  );
}
