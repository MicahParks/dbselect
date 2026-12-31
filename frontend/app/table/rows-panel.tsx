import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type { DataGridRequest } from "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faArrowRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowRotateLeft";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faEraser } from "@fortawesome/sharp-solid-svg-icons/faEraser";
import { faFileImport } from "@fortawesome/sharp-solid-svg-icons/faFileImport";
import { faFilterCircleXmark } from "@fortawesome/sharp-solid-svg-icons/faFilterCircleXmark";
import { faFilterSlash } from "@fortawesome/sharp-solid-svg-icons/faFilterSlash";
import { faHashtag } from "@fortawesome/sharp-solid-svg-icons/faHashtag";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import { faTrashUndo } from "@fortawesome/sharp-solid-svg-icons/faTrashUndo";
import { useMutation } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { RelationKind, RowEdits, type RelationDetails } from "~/gen/dbselect/v1/catalog_pb";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import type { RowCount } from "~/gen/dbselect/v1/result_pb";
import {
  cellAbsent,
  cellEdited,
  cellValue,
  gridColumns,
  rowState,
  toGridRows,
  type GridRow,
} from "~/grid/cells";
import { CellMenu, type MenuAction, type MenuState } from "~/grid/cell-menu";
import { CellViewer, type ViewerCell, movedCell } from "~/grid/cell-viewer";
import { exportTool } from "~/grid/export-tool";
import { InsertDrawer } from "~/grid/insert-drawer";
import { ResultGrid, type CellRef, type ResultGridHandle } from "~/grid/result-grid";
import { client, errorMessage } from "~/lib/api";
import { can, engineText, lacks, noRowKey } from "~/lib/engine";
import { useMedia } from "~/lib/media";
import { useNarrow } from "~/lib/narrow";
import { pageSizes, useSettings } from "~/lib/settings";
import { qualify } from "~/lib/syntax";
import { formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { columnFilters, sortKeys } from "./filters";
import { ImportDialog } from "./import-dialog";
import { insertId, keyIndexes, overlay, pendingCount, rowKey, rowKeyId } from "./pending";
import { CommittedBar, useUndoCommit } from "./committed-bar";
import { choiceLabel, committedLabel, timeOf } from "./committed";
import { PendingBar } from "./pending-bar";
import { conditionBox, keyPattern, narrowed, RowsFilter } from "./rows-filter";
import { tableId, useChanges } from "./store";

/** LoadedPage is a page of the table as the database sent it, with the request that read it. */
interface LoadedPage {
  request: string;
  rows: GridRow[];
  total: number;
}

/** PageTokens are the next-page tokens an engine that pages by token sent for one browse, by page number. */
interface PageTokens {
  browse: string;
  pages: Map<number, string>;
}

/** HeldCount is an exact count of the rows a browse reads: of names its filters and condition. */
interface HeldCount {
  of: string;
  rows: bigint;
}

/** countOf names the rows a count is of, which a page's number, size, and order do not change. */
function countOf(filters: DataGridRequest["filters"], where: string, merged: boolean): string {
  return JSON.stringify([filters, where, merged]);
}

/**
 * A pane this wide, in rem, holds the condition box and the rows' actions in one row; a narrower one gives each
 * its own. A short window, a phone on its side, has no row to spare, so there they share one sooner and the
 * actions fold under More.
 */
const ONE_ROW = 60;
const ONE_ROW_SHORT = 44;
const SHORT = "(height < 30rem)";

/**
 * RowsPanel browses a table's rows and collects its pending changes: edits, new rows, and deletions. `active`
 * is whether its tab is the one shown, which is when it offers its actions to the command palette.
 */
export function RowsPanel({ relation, active }: { relation: RelationDetails; active: boolean }) {
  const { connection, pending } = useWorkspace();
  const { schema, name } = relation;
  const table = tableId(schema, name);
  const changes = useChanges(pending, table);
  const columnNames = useMemo(() => relation.columns.map((c) => c.name), [relation]);
  const columnsInfo = useMemo(
    () => relation.columns.map((c) => ({ name: c.name, category: c.category })),
    [relation],
  );
  const viewerColumns = useMemo(
    () =>
      relation.columns.map((c) => ({ name: c.name, dataType: c.dataType, category: c.category })),
    [relation],
  );
  const enumLabels = useMemo(
    () =>
      new Map(
        relation.columns.filter((c) => c.enumLabels.length > 0).map((c) => [c.name, c.enumLabels]),
      ),
    [relation],
  );
  const columns = useMemo(
    () => gridColumns(columnsInfo, { sortable: true, filterable: true, pending: true, enumLabels }),
    [columnsInfo, enumLabels],
  );
  const keyColumns = useMemo(
    () => keyIndexes(columnNames, relation.rowKey),
    [columnNames, relation.rowKey],
  );

  const panel = useRef<HTMLDivElement>(null);
  const undo = useUndoCommit(schema, name, relation.rowKey, panel);
  const wide = !useNarrow(panel, useMedia(SHORT) ? ONE_ROW_SHORT : ONE_ROW);
  const grid = useRef<ResultGridHandle>(null);
  const [where, setWhere] = useState("");
  // applied is the condition the rows are read under, which the box may have moved on from.
  const applied = useRef("");
  const [condition, setCondition] = useState("");
  const [columnsFiltered, setColumnsFiltered] = useState(0);
  // merged reads the rows as the table's engine merges them, ClickHouse's FINAL.
  const merged = useRef(false);
  const [final, setFinal] = useState(false);
  const [total, setTotal] = useState<RowCount | null>(null);
  const [shown, setShown] = useState<GridRow[]>([]);
  const [error, setError] = useState<unknown>(null);
  const [viewer, setViewer] = useState<ViewerCell | null>(null);
  const [menu, setMenu] = useState<MenuState | null>(null);
  const [selected, setSelected] = useState<number[]>([]);
  const [inserting, setInserting] = useState(false);
  const [importing, setImporting] = useState(false);
  const lastRequest = useRef<DataGridRequest | null>(null);
  const loaded = useRef<LoadedPage | null>(null);
  const tokens = useRef<PageTokens>({ browse: "", pages: new Map() });
  // held goes with each page once the count is exact, so the server counts nothing again and reads a page near
  // the end from the end. Reading the rows again lets it go.
  const held = useRef<HeldCount | null>(null);
  const redraw = useRef(false);
  const counted = useMemo(
    () => total && { rows: Number(total.value), estimated: !total.exact },
    [total],
  );
  const settings = useSettings().data?.settings;
  const pageSize = settings?.defaultPageSize ?? 25;
  const sizes = useMemo(
    () => pageSizes(pageSize, settings?.maxPageSize ?? 1000),
    [pageSize, settings?.maxPageSize],
  );

  const qualified = qualify(connection.engine, schema, name);
  const words = engineText(connection.engine);
  const box = conditionBox(connection.engine);
  const isTable =
    relation.kind === RelationKind.TABLE ||
    relation.kind === RelationKind.PARTITIONED_TABLE ||
    relation.kind === RelationKind.FOREIGN_TABLE;

  // An import inserts and finds no row again, so it needs no row key.
  const writeReason = connection.readOnly
    ? "This session is read-only."
    : !isTable
      ? "Only tables can be edited."
      : "";
  const importReason = writeReason || lacks(connection, Capability.IMPORT);
  // A new row needs no row key; a change or a deletion finds its row by one.
  const insertReason =
    writeReason ||
    lacks(connection, Capability.EDIT) ||
    (relation.rowEdits === RowEdits.NONE ? "dbSelect does not write this table's rows." : "");
  const editReason =
    insertReason || (relation.rowEdits === RowEdits.ALL ? "" : noRowKey(connection.engine));

  const dataSource = useCallback(
    async (req: DataGridRequest) => {
      lastRequest.current = req;
      setColumnsFiltered(req.filters.length);
      const request = JSON.stringify([
        req.page,
        req.pageSize,
        req.sort,
        req.filters,
        applied.current,
        merged.current,
      ]);
      // A pending change redraws the page it was made on without reading it again.
      const drawn = redraw.current && loaded.current?.request === request ? loaded.current : null;
      redraw.current = false;
      try {
        let page = drawn;
        if (!page) {
          const offset = req.page * req.pageSize;
          const browse = JSON.stringify([
            req.pageSize,
            req.sort,
            req.filters,
            applied.current,
            merged.current,
          ]);
          if (tokens.current.browse !== browse) {
            tokens.current = { browse, pages: new Map() };
          }
          const counts = countOf(req.filters, applied.current, merged.current);
          const resp = await client.getRows(
            {
              connectionId: connection.id,
              schema,
              name,
              pageSize: req.pageSize,
              offset: BigInt(offset),
              sort: sortKeys(req.sort, columnsInfo),
              filters: columnFilters(req.filters, columnsInfo),
              where: applied.current,
              merged: merged.current,
              pageToken: tokens.current.pages.get(req.page) ?? "",
              total: held.current?.of === counts ? held.current.rows : undefined,
            },
            { signal: req.signal },
          );
          held.current = resp.total?.exact ? { of: counts, rows: resp.total.value } : null;
          if (tokens.current.browse === browse && resp.nextPageToken) {
            tokens.current.pages.set(req.page + 1, resp.nextPageToken);
          }
          page = {
            request,
            rows: toGridRows(resp.result?.rows ?? [], offset),
            total: Number(resp.total?.value ?? 0),
          };
          loaded.current = page;
          setTotal(resp.total ?? null);
          setError(null);
        }
        const rows = overlay(page.rows, columnNames, keyColumns, pending.changes(table));
        setShown(rows);
        return { rows, total: page.total };
      } catch (err) {
        if (!req.signal.aborted) {
          setError(err);
          setTotal(null);
        }
        throw err;
      }
    },
    [connection.id, schema, name, columnsInfo, columnNames, keyColumns, pending, table],
  );

  const read = () => {
    loaded.current = null;
    held.current = null;
    grid.current?.grid()?.reload();
  };

  const mounted = useRef(false);
  useEffect(() => {
    if (!mounted.current) {
      mounted.current = true;
      return;
    }
    const g = grid.current?.grid();
    if (g) {
      redraw.current = true;
      g.reload();
    }
  }, [changes]);

  const exact = useMutation({
    mutationFn: async () => {
      const filters = lastRequest.current?.filters ?? [];
      const of = countOf(filters, applied.current, merged.current);
      const resp = await client.countRows({
        connectionId: connection.id,
        schema,
        name,
        filters: columnFilters(filters, columnsInfo),
        where: applied.current,
        merged: merged.current,
      });
      return { of, rows: resp.count };
    },
    onSuccess: (count) => {
      held.current = count;
      setTotal({ value: count.rows, exact: true } as RowCount);
      if (loaded.current) {
        loaded.current.total = Number(count.rows);
      }
    },
    onError: (err) => notify(`The rows could not be counted: ${errorMessage(err)}`, "danger", 6000),
  });

  const firstPage = () => {
    const g = grid.current?.grid();
    if (g) {
      g.page = 0;
      g.reload();
    }
  };

  const apply = (next = where) => {
    applied.current = next.trim();
    setCondition(applied.current);
    setWhere(next);
    firstPage();
  };

  /** clearFilters shows every row again: no condition, and no filter on a column. */
  const clearFilters = () => {
    const g = grid.current?.grid();
    if (g && g.filters.length > 0) {
      g.filters = [];
    }
    apply("");
  };

  const merge = (on: boolean) => {
    merged.current = on;
    setFinal(on);
    firstPage();
  };

  const filterBy = (column: string, value: string | null) => {
    const type = relation.columns.find((c) => c.name === column)?.dataType ?? "";
    apply(narrowed(connection.engine, box, where.trim(), column, type, value));
  };

  /** stored is a row as the database sent it, whatever a pending edit shows in its cells; storedKey is its key. */
  const stored = (row: GridRow) => loaded.current?.rows.find((r) => r.__i === row.__i);
  const storedKey = (row: GridRow) => rowKey(stored(row) ?? row, keyColumns);

  const openViewer = (cell: CellRef, edit = false) =>
    setViewer({
      columns: viewerColumns,
      rows: shown,
      rowIndex: Math.max(
        shown.findIndex((r) => r.__i === cell.rowIndex),
        0,
      ),
      col: cell.col,
      edit,
    });
  const viewed = viewer?.rows.at(viewer.rowIndex);
  const reasonFor = (row: GridRow | undefined) =>
    row && rowState(row) === "inserted" ? insertReason : editReason;
  const viewerReason =
    editReason === "" && viewed && rowState(viewed) === "deleted"
      ? "This row is marked for deletion. Keep it to edit it."
      : reasonFor(viewed);

  const saveCell = (rowIndex: number, col: number, value: string | null | undefined) => {
    const row = viewer?.rows.at(rowIndex);
    const column = relation.columns[col];
    if (!row || !column) {
      return;
    }
    if (rowState(row) === "inserted") {
      pending.setInsertCell(table, insertId(row), column.name, value);
      return;
    }
    const original = stored(row);
    if (original) {
      pending.setCell(table, storedKey(row), column.name, value, cellValue(original, col));
    }
  };

  const deleteRows = (rows: GridRow[]) => {
    const inserts = rows.filter((r) => rowState(r) === "inserted").map(insertId);
    const keys = rows.filter((r) => rowState(r) !== "inserted").map(storedKey);
    if (inserts.length > 0) {
      pending.removeInserts(table, inserts);
    }
    if (keys.length > 0) {
      pending.delete(table, keys);
    }
  };
  const selectedRows = shown.filter((r) => selected.includes(r.__i));
  // New rows not yet committed are removed whatever finds a stored row; nothing selected says what a deletion needs.
  const deleteReason =
    selectedRows.length > 0 && selectedRows.every((r) => rowState(r) === "inserted")
      ? insertReason
      : editReason;
  const deleteSelected = () => {
    deleteRows(selectedRows);
    setSelected([]);
    const g = grid.current?.grid();
    if (g) {
      g.selectedKeys = [];
    }
  };

  /** rowActions are what a cell's row takes, by what is pending for it; none where it cannot be written. */
  const rowActions = (cell: CellRef): MenuAction[] => {
    const row = cell.row;
    if (reasonFor(row) !== "") {
      return [];
    }
    const column = relation.columns[cell.col];
    const original = stored(row);
    const remove = (label: string): MenuAction => ({
      label,
      icon: faTrash,
      danger: true,
      run: () => deleteRows([row]),
    });
    // A document may lack a field, which an edit can make it: Cell.absent.
    const unset: MenuAction[] =
      words.documents && editReason === "" && column && original && !cellAbsent(row, cell.col)
        ? [
            {
              label: "Unset field",
              icon: faEraser,
              run: () =>
                pending.setCell(
                  table,
                  storedKey(row),
                  column.name,
                  undefined,
                  cellValue(original, cell.col),
                ),
            },
          ]
        : [];
    const revertRow = () => pending.revertRow(table, rowKeyId(row));
    switch (rowState(row)) {
      case "inserted":
        return [remove("Remove new row")];
      case "deleted":
        return [{ label: "Keep row", icon: faTrashUndo, run: revertRow }];
      case "edited":
        return [
          ...(column && cellEdited(row, cell.col)
            ? [
                {
                  label: "Revert cell",
                  icon: faArrowRotateLeft,
                  run: () => pending.revertCell(table, rowKeyId(row), column.name),
                },
              ]
            : []),
          ...unset,
          { label: "Revert row", icon: faArrowRotateLeft, run: revertRow },
          remove("Delete row"),
        ];
      default:
        return [...unset, remove("Delete row")];
    }
  };
  /** filterOf is the cell menu's filter, which a key pattern offers on the key alone. */
  const filterOf = (col: number) =>
    box === keyPattern && relation.columns[col]?.name !== "key" ? undefined : filterBy;
  const menuRow = menu?.cell.row;
  const viewedCell: CellRef | undefined =
    viewer && viewed ? { row: viewed, col: viewer.col, rowIndex: viewed.__i } : undefined;

  const filters = columnsFiltered + (condition === "" ? 0 : 1);
  const exported = {
    columns: viewerColumns,
    rows: shown,
    filename: `${schema}.${name}`,
    table: qualified,
    grid,
  };
  const exporting = exportTool(connection.engine, exported, 4);

  const filter = (
    <RowsFilter
      box={box}
      where={where}
      condition={condition}
      filters={filters}
      onType={setWhere}
      onApply={apply}
      onClear={clearFilters}
    />
  );

  const tools: ToolbarItem[] = [
    ...(wide ? [{ id: "filter", slot: filter, grow: true, basis: 20 }] : []),
    {
      id: "insert",
      label: "Insert",
      icon: faPlus,
      appearance: "outlined",
      keep: 9,
      disabled: insertReason !== "",
      why: insertReason,
      onSelect: () => setInserting(true),
    },
    {
      id: "delete",
      label: "Delete",
      suffix: selectedRows.length > 0 ? ` ${selectedRows.length}` : "",
      icon: faTrash,
      variant: selectedRows.length > 0 ? "danger" : "neutral",
      appearance: selectedRows.length > 0 ? "outlined" : "plain",
      keep: 8,
      disabled: deleteReason !== "" || selectedRows.length === 0,
      why: deleteReason || (selectedRows.length === 0 ? "Select rows to delete them" : ""),
      onSelect: deleteSelected,
    },
    {
      id: "refresh",
      label: "Refresh rows",
      icon: faArrowsRotate,
      iconOnly: true,
      keep: 6,
      onSelect: read,
    },
    ...(relation.mergesRows
      ? [
          {
            id: "final",
            slot: (
              <>
                <wa-switch
                  id="merged-rows"
                  size="s"
                  checked={final}
                  onInput={(e) => merge((e.target as WaSwitch).checked)}
                >
                  FINAL
                </wa-switch>
                <wa-tooltip for="merged-rows">
                  Show the rows merged, as SELECT … FINAL reads them: slower on a large table.
                </wa-tooltip>
              </>
            ),
          },
        ]
      : []),
    exporting,
    {
      id: "import",
      label: "Import",
      icon: faFileImport,
      keep: 2,
      disabled: importReason !== "",
      why: importReason || "a CSV or JSON file",
      onSelect: () => setImporting(true),
    },
    ...(can(connection, Capability.DATA_COMPARE)
      ? [
          {
            id: "undo-commit",
            label: "Undo commit",
            icon: faArrowRotateLeft,
            place: "more" as const,
            disabled: undo.undoable.length === 0 || undo.stage.isPending,
            why:
              undo.undoable.length === 0
                ? "Nothing committed here since you connected"
                : "stage the opposite changes for review",
            ...(undo.undoable.length > 1
              ? {
                  choices: undo.undoable.map((c) => ({
                    id: c.undoId,
                    label: choiceLabel(c),
                    onSelect: () => undo.stage.mutate(c),
                  })),
                }
              : { onSelect: () => undo.undoable[0] && undo.stage.mutate(undo.undoable[0]) }),
          },
        ]
      : []),
    ...(!wide && total && !total.exact
      ? [
          {
            id: "count",
            label: "Count exactly",
            icon: faHashtag,
            place: "more" as const,
            disabled: exact.isPending,
            why: "the count is an estimate",
            onSelect: () => exact.mutate(),
          },
        ]
      : []),
  ];

  useCommands((): Command[] => {
    if (!active) {
      return [];
    }
    const group = "This table's rows";
    const detail = `${schema}.${name}`;
    return [
      ...(insertReason === ""
        ? [
            {
              id: "rows:insert",
              group,
              label: "Insert a row",
              detail,
              icon: faPlus,
              keywords: "add new",
              run: () => setInserting(true),
            },
          ]
        : []),
      {
        id: "rows:refresh",
        group,
        label: "Refresh rows",
        detail,
        icon: faArrowsRotate,
        keywords: "reload read again",
        run: read,
      },
      ...(undo.undoable[0]
        ? [
            {
              id: "rows:undo-commit",
              group,
              label: `Undo commit of ${detail}`,
              detail: `${committedLabel(undo.undoable[0].count)} at ${timeOf(undo.undoable[0].at)}`,
              icon: faArrowRotateLeft,
              keywords: "revert put back old values",
              run: () => undo.undoable[0] && undo.stage.mutate(undo.undoable[0]),
            },
          ]
        : []),
      ...(importReason === ""
        ? [
            {
              id: "rows:import",
              group,
              label: "Import a file…",
              detail,
              icon: faFileImport,
              keywords: "csv json load",
              run: () => setImporting(true),
            },
          ]
        : []),
      ...(filters > 0
        ? [
            {
              id: "rows:clear",
              group,
              label: "Clear filters",
              detail,
              icon: faFilterCircleXmark,
              keywords: "where condition show every row",
              run: clearFilters,
            },
          ]
        : []),
      ...(total && !total.exact
        ? [
            {
              id: "rows:count",
              group,
              label: "Count exactly",
              detail,
              icon: faHashtag,
              run: () => exact.mutate(),
            },
          ]
        : []),
      ...(exporting.choices ?? []).map((choice) => ({
        id: `rows:export:${choice.id}`,
        group,
        label: `Export: ${choice.label}`,
        detail,
        icon: choice.icon,
        keywords: "save copy rows",
        run: choice.onSelect,
      })),
    ];
  });

  const empty =
    filters > 0 ? (
      <EmptyState
        icon={faFilterSlash}
        title="No rows match"
        actions={
          <wa-button size="s" appearance="outlined" onClick={clearFilters}>
            Clear filters
          </wa-button>
        }
      >
        {condition !== "" && (
          <>
            Nothing meets{" "}
            <span className="mono rows-condition">
              {box.prefix} {condition}
            </span>
            {columnsFiltered > 0 ? " under the columns' filters." : "."}
          </>
        )}
        {condition === "" && "Nothing meets the columns' filters."}
      </EmptyState>
    ) : (
      <EmptyState
        icon={faTable}
        title={isTable ? "This table is empty" : "No rows here"}
        actions={
          insertReason === "" || importReason === "" ? (
            <>
              {insertReason === "" && (
                <wa-button size="s" appearance="outlined" onClick={() => setInserting(true)}>
                  Insert a row
                </wa-button>
              )}
              {importReason === "" && (
                <wa-button size="s" appearance="plain" onClick={() => setImporting(true)}>
                  Import a file…
                </wa-button>
              )}
            </>
          ) : undefined
        }
      >
        {insertReason === ""
          ? "A row you insert is staged here until you commit it."
          : isTable
            ? insertReason
            : "Its query returns nothing now."}
      </EmptyState>
    );

  return (
    <div ref={panel} className="rows-panel">
      {!wide && <div className="rows-filter-row">{filter}</div>}
      <Toolbar
        label="Rows"
        className="rows-bar"
        items={tools}
        end={
          total && (
            <>
              <span className="rows-total">
                <strong>
                  {total.exact ? "" : "~"}
                  {formatCount(total.value)}
                </strong>{" "}
                {total.value === 1n ? "row" : "rows"}
              </span>
              {!total.exact && wide && (
                <wa-button
                  size="s"
                  appearance="plain"
                  loading={exact.isPending}
                  onClick={() => exact.mutate()}
                >
                  count exactly
                </wa-button>
              )}
            </>
          )
        }
      />
      <ResultGrid
        ref={grid}
        label={`Rows of ${schema}.${name}`}
        columns={columns}
        dataSource={dataSource}
        paginate
        pageSize={pageSize}
        pageSizeOptions={sizes}
        total={counted}
        selectable
        empty={empty}
        failure={
          error !== null && (
            <ErrorCallout title="Rows could not be loaded" error={error} onRetry={read}>
              {filters > 0 && (
                <wa-button size="s" appearance="plain" onClick={clearFilters}>
                  Clear filters
                </wa-button>
              )}
            </ErrorCallout>
          )
        }
        onCellClick={(cell) => openViewer(cell)}
        onCellContextMenu={(cell, event) => setMenu({ cell, x: event.clientX, y: event.clientY })}
        onSelectionChange={setSelected}
      />
      <PendingBar
        schema={schema}
        name={name}
        changes={changes}
        keyed={relation.rowKey.length > 0}
        onCommitted={read}
      />
      {pendingCount(changes) === 0 && <CommittedBar undo={undo} />}
      <CellMenu
        state={menu}
        columns={viewerColumns}
        table={qualified}
        onClose={() => setMenu(null)}
        onView={(cell) => openViewer(cell)}
        onEdit={
          menuRow && reasonFor(menuRow) === "" && rowState(menuRow) !== "deleted"
            ? (cell) => openViewer(cell, true)
            : undefined
        }
        actions={menu ? rowActions(menu.cell) : []}
        onFilter={menu ? filterOf(menu.cell.col) : undefined}
      />
      <InsertDrawer
        open={inserting}
        relation={relation}
        onClose={() => setInserting(false)}
        onInsert={(values) => pending.insert(table, values)}
      />
      <ImportDialog
        open={importing}
        relation={relation}
        onClose={() => setImporting(false)}
        onImported={read}
      />
      <CellViewer
        cell={viewer}
        edit={{ reason: viewerReason, onSave: saveCell }}
        menu={{
          table: qualified,
          actions: viewedCell ? rowActions(viewedCell) : [],
          onFilter: viewer ? filterOf(viewer.col) : undefined,
        }}
        onClose={() => setViewer(null)}
        onMove={(dr, dc) => setViewer((v) => v && movedCell(v, dr, dc))}
      />
    </div>
  );
}
