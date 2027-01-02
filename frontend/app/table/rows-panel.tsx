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
import { faFlaskVial } from "@fortawesome/sharp-solid-svg-icons/faFlaskVial";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import { faTrashUndo } from "@fortawesome/sharp-solid-svg-icons/faTrashUndo";
import { useMutation } from "@tanstack/react-query";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";

import { wordOf } from "~/files/kinds";
import { ErrorCallout } from "~/components/error-callout";
import { EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import {
  type ColumnDetails,
  type RelationDetails,
  RelationKind,
  RowEdits,
} from "~/gen/dbselect/v1/catalog_pb";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { type Dump, type DumpTable, DumpTableState } from "~/gen/dbselect/v1/dump_pb";
import { DbfDeleted, JsonRows, type OpenFile } from "~/gen/dbselect/v1/files_pb";
import { type RowCount, TypeCategory } from "~/gen/dbselect/v1/result_pb";
import {
  cellAbsent,
  cellClass,
  cellEdited,
  cellValue,
  gridColumns,
  rowState,
  toGridRows,
  type GridRow,
} from "~/grid/cells";
import { CellMenu, type MenuAction, type MenuState } from "~/grid/cell-menu";
import {
  barren,
  dumpQuery,
  isAwaited,
  partialWhy,
  notWritten,
  standingOf,
  unfinished,
  useRowsEngine,
} from "~/dump/model";
import { overCut } from "~/dump/over-cut";
import { TableNotice } from "~/dump/table-notice";
import type { RowsFile } from "~/files/actions";
import { FileNotice, STALE } from "~/files/file-notice";
import { GoToRow, type GoToRowHandle } from "~/files/go-to-row";
import { fileName, kindOf, openFileQuery, readAt } from "~/files/model";
import { SearchField } from "~/files/search-field";
import { Looking } from "~/files/looking";
import { searching, untilRead } from "~/files/until-read";
import { CellViewer, type ViewerCell, movedCell } from "~/grid/cell-viewer";
import { exportTool } from "~/grid/export-tool";
import { InsertDrawer } from "~/grid/insert-drawer";
import { ResultGrid, type CellRef, type ResultGridHandle } from "~/grid/result-grid";
import { client, errorMessage, queryClient } from "~/lib/api";
import { can, engineText, lacks, noRowKey } from "~/lib/engine";
import { useMedia } from "~/lib/media";
import { useNarrow } from "~/lib/narrow";
import { relationQuery } from "~/lib/session";
import { pageSizes, useSettings } from "~/lib/settings";
import { qualify } from "~/lib/syntax";
import { formatCount } from "~/lib/text";
import { testDataWhy, useOpenTestData } from "~/test-data/entry";
import { openExport } from "~/tools/open";
import { useWorkspace } from "~/workspace/context";
import { filters as filtersBy, sorts, timeOfDay } from "./column-tools";
import { columnFilters, sortKeys } from "./filters";
import { fixedColumn } from "./fixed-column";
import { type EditExport, EditExportDialog } from "./edit-export-dialog";
import { ImportDialog } from "./import-dialog";
import { insertId, isSent, keyOf, overlay, pendingCount, rowKeyId, type Value } from "./pending";
import { CommittedBar, useUndoCommit } from "./committed-bar";
import { choiceLabel, committedLabel, timeOf } from "./committed";
import { PendingBar } from "./pending-bar";
import { fieldsPast, sameNames, tableRows, withFields } from "./read-rows";
import { conditionBox, keyPattern, narrowed, RowsFilter } from "./rows-filter";
import { tableId, useChanges } from "./store";

/** LoadedPage is a page of the table as the database sent it, with the request that read it. */
interface LoadedPage {
  request: string;
  rows: GridRow[];
  types?: Map<string, string>;
  total: number;
}

/**
 * Drawn is the page on the screen: its rows with the pending changes over them, and as the database sent them. Their
 * cells are under the places the columns of `layout` have.
 */
interface Drawn {
  layout: string;
  rows: GridRow[];
  read: GridRow[];
  /** types are the columns' types in a page of documents, which may hold more of them than the sample did. */
  types?: Map<string, string>;
}

const NOTHING: GridRow[] = [];

/** RowsViewer is the viewer with the page its cell was opened from, which an edit's old value is taken from. */
type RowsViewer = ViewerCell & { read: GridRow[] };

/** nameOf names a row to the grid: a table's by its key, a file's by its place. */
function nameOf(row: GridRow): string {
  return String(row.__id ?? row.__i);
}

/** NO_KEY is why a row cannot be written: an engine may leave a key out of SELECT *. */
const NO_KEY = "This row was read without its key, so dbSelect could not find it again.";

const COMMITTING = "This row is being committed. Change it once that ends.";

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
function countOf(
  filters: DataGridRequest["filters"],
  where: string,
  search: string,
  merged: boolean,
): string {
  return JSON.stringify([filters, where, search, merged]);
}

/** TYPING_MS is how long after the last letter typed a file is searched. */
const TYPING_MS = 300;

/** Found is a row to go to by its number in its file; each time it is asked for is another. */
export interface Found {
  row: number;
}

/**
 * A pane this wide, in rem, holds the condition box and the rows' actions in one row; a narrower one gives each
 * its own. A short window, a phone on its side, has no row to spare, so there they share one sooner and the
 * actions fold under More.
 */
const ONE_ROW = 60;
const ONE_ROW_SHORT = 44;
const SHORT = "(height < 30rem)";

const COUNTING_MS = 1000;

/** The grid has asked for the page it goes back to by then. */
const GIVEN_UP_MS = 1000;

/** The grid has drawn the page a row is on by then. */
const SCROLL_MS = 60;

/** noRows says what a file without a row holds. */
function noRows(file: OpenFile): string {
  const name = fileName(file.file?.path ?? "");
  if (file.sheet) {
    return file.sheet.headerRow === 0
      ? `${file.sheet.name} of ${name} holds no cell.`
      : `${file.sheet.name} of ${name} has a header row and nothing under it.`;
  }
  if (file.file?.json) {
    return file.file.json.rows === JsonRows.ARRAY
      ? `${name} is an empty array.`
      : `${name} holds no element.`;
  }
  if (file.file?.dbf) {
    return `${name} holds no record${file.dbfFacts?.deletedRows ? " that is not deleted" : ""}.`;
  }
  return `${name} ${file.file?.csv?.header ? "has a header row and nothing under it." : "holds nothing but empty lines."}`;
}

/** refreshFile asks what is known of a table's file now. */
async function refreshFile(connectionId: string, table: string): Promise<OpenFile | undefined> {
  const query = openFileQuery(connectionId, table);
  await queryClient.invalidateQueries({ queryKey: query.queryKey });
  return queryClient.fetchQuery(query).catch(() => undefined);
}

/** refreshDump asks how far a connection's dump is read now. */
async function refreshDump(connectionId: string): Promise<Dump | undefined> {
  return (
    (await queryClient
      .fetchQuery({ ...dumpQuery(connectionId), staleTime: 0 })
      .catch(() => null)) ?? undefined
  );
}

/**
 * RowsPanel browses a table's rows and collects its pending changes: edits, new rows, and deletions. `active`
 * is whether its tab is the one shown, which is when it offers its actions to the command palette. A table that is
 * a data file has `source`: its rows are searched, numbered, and gone to by number, and never written. One read out
 * of a dump has `dumped`, and is the same but for what is said of its file. `searchFirst` is searched for from the
 * start.
 */
export function RowsPanel({
  relation: described,
  active,
  source,
  dumped,
  searchFirst = "",
  goTo,
}: {
  relation: RelationDetails;
  active: boolean;
  source?: RowsFile;
  dumped?: { dump: Dump; table: DumpTable };
  searchFirst?: string;
  goTo?: Found | null;
}) {
  const file = source?.file;
  const stale = (file?.changed ?? dumped?.dump.changed ?? "") !== "";
  const { connection, pending } = useWorkspace();
  // fields are those that pages of documents held and the sample the columns come from did not.
  const [fields, setFields] = useState<ColumnDetails[]>([]);
  const relation = useMemo(() => withFields(described, fields), [described, fields]);
  const { schema, name } = relation;
  const table = tableId(schema, name);
  const changes = useChanges(pending, table);
  const columnNames = useMemo(() => relation.columns.map((c) => c.name), [relation]);
  // A time of day is filtered as its text, where a date's filter asks for days.
  const columnsInfo = useMemo(
    () =>
      relation.columns.map((c) => ({
        name: c.name,
        category: timeOfDay(c.dataType) ? TypeCategory.TEXT : c.category,
      })),
    [relation],
  );
  const enumLabels = useMemo(
    () =>
      new Map(
        relation.columns.filter((c) => c.enumLabels.length > 0).map((c) => [c.name, c.enumLabels]),
      ),
    [relation],
  );
  const { unsorted, unfiltered } = useMemo(() => {
    const without = (takes: typeof sorts) =>
      new Set(relation.columns.filter((c) => !takes(connection.engine, c)).map((c) => c.name));
    return { unsorted: without(sorts), unfiltered: without(filtersBy) };
  }, [connection.engine, relation]);
  // searched is the text every column is searched for, which the box may have moved on from.
  const searched = useRef(searchFirst);
  const entered = useRef(false);
  const [search, setSearch] = useState(searchFirst);
  const isFile = file !== undefined || dumped !== undefined;
  // Every format but CSV numbers its rows as the file does, the ones that are left out too.
  const skips = file !== undefined && kindOf(file) !== "csv";
  const marked = file?.file?.dbf !== undefined && file.file.dbf.deleted !== DbfDeleted.LEAVE_OUT;
  const marksDeleted = useRef(marked);
  marksDeleted.current = marked;
  const rowsRead = file?.rows ?? dumped?.table.rows;
  const digits = String(rowsRead ?? 0n).length;
  const generated = dumped?.table.generatedColumns.join("\n");
  // Of a table not all read, the rows there are browsed, and nothing is answered as if they were all.
  const partial = dumped ? partialWhy(dumped.dump, dumped.table) : "";
  const fixed = stale || partial !== "";
  const columns = useMemo(
    () =>
      gridColumns(columnsInfo, {
        sortable: !fixed,
        unsorted,
        unfiltered,
        filterable: !fixed,
        pending: true,
        enumLabels,
        file: isFile
          ? {
              search: () => searched.current,
              digits,
              generated: generated?.split("\n"),
              shown: file?.sheet?.shown,
            }
          : undefined,
      }),
    [
      columnsInfo,
      unsorted,
      unfiltered,
      enumLabels,
      isFile,
      fixed,
      digits,
      generated,
      file?.sheet?.shown,
    ],
  );
  const { rowKey } = relation;
  // layout is the table's columns in their order. All the grid holds by a column's place goes when it changes.
  const layout = useMemo(() => (isFile ? "" : JSON.stringify(columnNames)), [isFile, columnNames]);

  const panel = useRef<HTMLDivElement>(null);
  const undo = useUndoCommit(schema, name, panel);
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
  const [drawn, setDrawn] = useState<Drawn>({ layout, rows: NOTHING, read: NOTHING });
  const shown = drawn.layout === layout ? drawn.rows : NOTHING;
  const viewerColumns = useMemo(
    () =>
      relation.columns.map(({ name, dataType, category, identity, generated, beyond }) => ({
        name,
        dataType: drawn.types?.get(name) ?? dataType,
        category,
        identity,
        generated,
        beyond,
        page: true,
      })),
    [relation, drawn.types],
  );
  const [error, setError] = useState<unknown>(null);
  const [viewer, setViewer] = useState<RowsViewer | null>(null);
  const [menu, setMenu] = useState<MenuState | null>(null);
  const [selected, setSelected] = useState<string[]>([]);
  const [inserting, setInserting] = useState(false);
  const [importing, setImporting] = useState(false);
  const lastRequest = useRef<DataGridRequest | null>(null);
  const loaded = useRef<LoadedPage | null>(null);
  const tokens = useRef<PageTokens>({ browse: "", pages: new Map() });
  // held goes with each page once the count is exact, so the server counts nothing again and reads a page near
  // the end from the end. Reading the rows again lets it go.
  const held = useRef<HeldCount | null>(null);
  const recounts = useRef(0);
  const redraw = useRef(false);
  const reads = useRef(0);
  // checked is a page whose columns are not the table's, though the table was read again since.
  const checked = useRef("");
  const counted = useMemo(
    () =>
      total && {
        rows: Number(total.value),
        estimated: !total.exact && !total.counting,
        counting: total.counting,
      },
    [total],
  );
  const [ordered, setOrdered] = useState(true);
  const [editExport, setEditExport] = useState<{ open: boolean; round: number; of?: EditExport }>({
    open: false,
    round: 0,
  });
  const goToField = useRef<GoToRowHandle>(null);
  // found is the row last gone to, by its number in the file, and scrolled whether the grid has shown it.
  const found = useRef<{
    row: number;
    place: number;
    scrolled: boolean;
    sought?: boolean;
  } | null>(null);
  const isDumped = dumped !== undefined;
  const isStale = useRef(stale);
  isStale.current = stale;
  // A dump's table whose rows are not in it, or not reached by a read that stopped, has none to ask for.
  const none = dumped ? barren(dumped.dump, dumped.table) : "";
  const unread = useRef(none);
  unread.current = none;
  const [asking, setAsking] = useState(false);
  const settings = useSettings().data?.settings;
  const pageSize = settings?.defaultPageSize ?? 25;
  const sizes = useMemo(
    () => pageSizes(pageSize, settings?.maxPageSize ?? 1000),
    [pageSize, settings?.maxPageSize],
  );

  const server = useRowsEngine(connection);
  const qualified = qualify(server, schema, name);
  const words = engineText(connection.engine);
  const documents = words.documents;
  const box = conditionBox(connection.engine);
  const isTable =
    relation.kind === RelationKind.TABLE ||
    relation.kind === RelationKind.PARTITIONED_TABLE ||
    relation.kind === RelationKind.FOREIGN_TABLE;

  // An import inserts and finds no row again, so it needs no row key.
  const writeReason = dumped
    ? notWritten(connection)
    : connection.readOnly
      ? "This session is read-only."
      : !isTable
        ? "Only tables can be edited."
        : "";
  const importReason = writeReason || lacks(connection, Capability.IMPORT);
  const fills =
    can(connection, Capability.TEST_DATA) &&
    (relation.kind === RelationKind.TABLE || relation.kind === RelationKind.PARTITIONED_TABLE);
  const fillReason = testDataWhy(connection);
  const openTestData = useOpenTestData(connection);
  // A new row needs no row key; a change or a deletion finds its row by one.
  const insertReason =
    writeReason ||
    lacks(connection, Capability.EDIT) ||
    (relation.rowEdits === RowEdits.NONE ? "dbSelect does not write this table's rows." : "");
  const editReason =
    insertReason || (relation.rowEdits === RowEdits.ALL ? "" : noRowKey(connection.engine));

  // looking stops the read under way, and givenUp says that the page before it is drawn again as it was.
  const looking = useRef<AbortController | null>(null);
  const givenUp = useRef(false);
  const dataSource = useCallback(
    async (req: DataGridRequest) => {
      lastRequest.current = req;
      setColumnsFiltered(req.filters.length);
      setOrdered(
        req.sort.length + req.filters.length === 0 &&
          applied.current === "" &&
          searched.current === "",
      );
      // Nothing more is read of a file that changed: what was read of it stays in sight.
      if (isStale.current && loaded.current) {
        return { rows: loaded.current.rows, total: loaded.current.total };
      }
      if (unread.current !== "") {
        setTotal(null);
        setError(null);
        setDrawn({ layout, rows: NOTHING, read: NOTHING });
        return { rows: [], total: 0 };
      }
      const request = JSON.stringify([
        req.page,
        req.pageSize,
        req.sort,
        req.filters,
        applied.current,
        searched.current,
        merged.current,
        layout,
        rowKey,
      ]);
      // A pending change redraws the page it was made on without reading it again, and so does a filter given up.
      const again = redraw.current || givenUp.current;
      const kept = again && loaded.current?.request === request ? loaded.current : null;
      redraw.current = false;
      const stop = new AbortController();
      const signal = AbortSignal.any([req.signal, stop.signal]);
      looking.current = stop;
      setAsking(!kept);
      try {
        let page = kept;
        if (!page) {
          const offset = req.page * req.pageSize;
          const browse = JSON.stringify([
            req.pageSize,
            req.sort,
            req.filters,
            applied.current,
            searched.current,
            merged.current,
          ]);
          if (tokens.current.browse !== browse) {
            tokens.current = { browse, pages: new Map() };
          }
          const counts = countOf(req.filters, applied.current, searched.current, merged.current);
          const ask = () =>
            client.getRows(
              {
                connectionId: connection.id,
                schema,
                name,
                pageSize: req.pageSize,
                offset: BigInt(offset),
                sort: sortKeys(req.sort, columnsInfo),
                filters: [
                  ...columnFilters(req.filters, columnsInfo),
                  ...searching(searched.current),
                ],
                where: applied.current,
                merged: merged.current,
                pageToken: tokens.current.pages.get(req.page) ?? "",
                total: held.current?.of === counts ? held.current.rows : undefined,
              },
              { signal },
            );
          const resp = await (isFile ? untilRead(ask, signal) : ask());
          held.current = resp.total?.exact ? { of: counts, rows: resp.total.value } : null;
          if (tokens.current.browse === browse && resp.nextPageToken) {
            tokens.current.pages.set(req.page + 1, resp.nextPageToken);
          }
          const sentColumns = resp.result?.columns ?? [];
          const sent = sentColumns.map((c) => c.name);
          const differs = JSON.stringify([sent, columnNames]);
          if (
            !isFile &&
            !documents &&
            !sameNames(sent, columnNames) &&
            checked.current !== differs
          ) {
            // The table's columns are not those known, so it is read again before a row of it is drawn.
            await queryClient.fetchQuery({
              ...relationQuery(connection.id, schema, name),
              staleTime: 0,
            });
            checked.current = differs;
            signal.throwIfAborted();
          }
          const past = documents ? fieldsPast(sentColumns, columnNames) : [];
          if (past.length > 0) {
            setFields((before) => [
              ...before,
              ...past.filter((f) => !before.some((b) => b.name === f.name)),
            ]);
          }
          reads.current += 1;
          const rows = isFile
            ? toGridRows(resp.result?.rows ?? [], offset)
            : tableRows(resp.result, offset, columnNames, rowKey, reads.current);
          if (!isFile && !documents) {
            rows.forEach((r) => (r.__lacking = "not read"));
          }
          if (marksDeleted.current) {
            // The first column of a dBASE file with its deleted rows says which they are.
            rows.forEach((r) => (r.__deleted = r.c0 === "true" ? 1 : null));
          }
          page = {
            request,
            rows,
            types: documents ? new Map(sentColumns.map((c) => [c.name, c.dataType])) : undefined,
            total: Number(resp.total?.value ?? 0),
          };
          loaded.current = page;
          setTotal(resp.total ?? null);
          setError(null);
        }
        const at = found.current;
        const rows = isFile
          ? page.rows.map((r) => (r.__n === at?.row ? { ...r, __found: 1 } : r))
          : overlay(page.rows, columnNames, pending.changes(table));
        setDrawn({ layout, rows, read: page.rows, types: page.types });
        const place = at && !at.scrolled ? rows.findIndex((r) => r.__found) : -1;
        if (at && place >= 0) {
          at.scrolled = true;
          window.setTimeout(
            () => grid.current?.grid()?.scrollToIndex(place, { align: "center" }),
            SCROLL_MS,
          );
        } else if (at && !at.scrolled && !at.sought && page.total > at.place) {
          // The grid knew of fewer pages when it was sent there: a filter's.
          at.sought = true;
          const to = Math.floor(at.place / req.pageSize);
          window.setTimeout(() => {
            const g = grid.current?.grid();
            if (g && found.current === at) {
              g.page = to;
            }
          });
        }
        if (isFile && !entered.current) {
          // A file opened from another screen leaves nothing in focus: its rows take it, and the arrow keys work.
          entered.current = true;
          window.setTimeout(
            () => document.activeElement === document.body && grid.current?.grid()?.focus(),
            SCROLL_MS,
          );
        }
        return { rows, total: page.total };
      } catch (err) {
        if (stop.signal.aborted && !req.signal.aborted) {
          return { rows: loaded.current?.rows ?? [], total: loaded.current?.total ?? 0 };
        }
        if (isFile && !req.signal.aborted) {
          // The file may be the reason: what is known of it now says so, over the rows read before.
          const now = isDumped
            ? await refreshDump(connection.id)
            : await refreshFile(connection.id, name);
          if (now && now.changed !== "" && loaded.current) {
            return { rows: loaded.current.rows, total: loaded.current.total };
          }
        }
        if (!req.signal.aborted) {
          setError(err);
          setTotal(null);
        }
        throw err;
      } finally {
        if (!req.signal.aborted) {
          setAsking(false);
        }
      }
    },
    [
      connection.id,
      schema,
      name,
      columnsInfo,
      columnNames,
      layout,
      rowKey,
      documents,
      pending,
      table,
      isFile,
      isDumped,
    ],
  );

  /** giveUp stops a filter, a search, or a sort under way, and goes back to the rows shown before it. */
  const giveUp = () => {
    const g = grid.current?.grid();
    const last =
      loaded.current && loaded.current.request !== "" ? loaded.current.request : undefined;
    looking.current?.abort();
    if (!g || last === undefined) {
      clearFilters();
      return;
    }
    const [page, , sort, columnFiltersThen, condition, text] = JSON.parse(last) as [
      number,
      number,
      DataGridRequest["sort"],
      DataGridRequest["filters"],
      string,
      string,
      boolean,
    ];
    applied.current = condition;
    searched.current = text;
    setWhere(condition);
    setCondition(condition);
    setSearch(text);
    givenUp.current = true;
    g.filters = columnFiltersThen;
    g.sort = sort;
    g.page = page;
    g.reload();
    window.setTimeout(() => (givenUp.current = false), GIVEN_UP_MS);
  };

  const read = () => {
    // The rows a file had are kept until others come: a file that changed has none to give in their place.
    loaded.current = isFile && loaded.current ? { ...loaded.current, request: "" } : null;
    held.current = null;
    recounts.current += 1;
    grid.current?.grid()?.reload();
  };

  // A file read again, as it is on disk now or another way, has other rows.
  const opened = file && readAt(file);
  const wasOpened = useRef(opened);
  useEffect(() => {
    if (opened !== wasOpened.current) {
      wasOpened.current = opened;
      read();
    }
  }, [opened]);

  // The rows found so far are counted on while the file is read, and then for good.
  const counting = total?.counting === true;
  const standing = dumped && standingOf(dumped.dump, dumped.table);
  const doneReading =
    file?.done ?? !(standing === "reading" || standing === "listed" || standing === "unreached");
  useEffect(() => {
    if (counting && rowsRead !== undefined) {
      setTotal({ value: rowsRead, exact: doneReading, counting: !doneReading } as RowCount);
      if (loaded.current) {
        loaded.current.total = Number(rowsRead);
      }
    }
  }, [counting, rowsRead, doneReading]);

  // A read that was stopped ends a little further on than where it was told to: the grid and the notice count alike.
  useEffect(() => {
    if (partial === "" || !total || rowsRead === undefined || total.value === rowsRead) {
      return;
    }
    if (total.value > rowsRead) {
      void refreshDump(connection.id);
      return;
    }
    setTotal({ value: rowsRead, exact: true, counting: false } as RowCount);
    if (loaded.current) {
      loaded.current.total = Number(rowsRead);
    }
  }, [partial, total?.value, rowsRead, connection.id]);

  // A dump is asked how far it is while a table of it is counted, which an archive's own list starts no read of.
  useEffect(() => {
    if (!isDumped || !counting) {
      return;
    }
    const timer = window.setInterval(() => void refreshDump(connection.id), COUNTING_MS);
    return () => window.clearInterval(timer);
  }, [isDumped, counting, connection.id]);
  // The page drawn is read again when the read has come to rows it has room for, or to the table's end.
  const comeTo = dumped && `${none === ""} ${doneReading}`;
  const wasAt = useRef({ comeTo, rowsRead });
  useEffect(() => {
    if (comeTo === undefined || asking) {
      return;
    }
    const was = wasAt.current;
    wasAt.current = { comeTo, rowsRead };
    const short = shown.length < (lastRequest.current?.pageSize ?? 0);
    if (was.comeTo !== comeTo || (short && was.rowsRead !== rowsRead)) {
      read();
    }
  }, [comeTo, rowsRead, asking]);

  /** goToRow is false where no row has the number. */
  const goToRow = async (row: number): Promise<boolean> => {
    let place = row - 1;
    if (skips) {
      try {
        const at = await client.findFileRow({
          connectionId: connection.id,
          table: name,
          number: BigInt(row),
        });
        if (!at.found) {
          return false;
        }
        place = Number(at.place);
      } catch (err) {
        notify(errorMessage(err), "danger", 6000);
        return true;
      }
    }
    const g = grid.current?.grid();
    if (!g) {
      return true;
    }
    found.current = { row, place, scrolled: false };
    const page = Math.floor(place / g.pageSize);
    if (g.page === page) {
      redraw.current = true;
      g.reload();
    } else {
      g.page = page;
    }
    return true;
  };
  /** showInOrder shows every row of the file in its order, and goes to one. */
  const showInOrder = (row: number) => {
    const g = grid.current?.grid();
    if (!g) {
      return;
    }
    g.filters = [];
    g.sort = [];
    applied.current = "";
    searched.current = "";
    setWhere("");
    setCondition("");
    setSearch("");
    void goToRow(row);
    g.reload();
  };
  const goingTo = useRef(goTo);
  useEffect(() => {
    if (goTo && goTo !== goingTo.current) {
      showInOrder(goTo.row);
    }
    goingTo.current = goTo;
  }, [goTo]);

  useEffect(() => {
    if (!isFile || !active) {
      return;
    }
    const onKey = (event: KeyboardEvent) => {
      if ((event.ctrlKey || event.metaKey) && !event.shiftKey && event.key.toLowerCase() === "g") {
        event.preventDefault();
        goToField.current?.focus();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [isFile, active]);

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

  /** countedNow names the rows shown now: an exact count that comes back later than them is of other rows. */
  const countedNow = () =>
    JSON.stringify([
      connection.id,
      table,
      recounts.current,
      countOf(
        lastRequest.current?.filters ?? [],
        applied.current,
        searched.current,
        merged.current,
      ),
    ]);
  const exact = useMutation({
    mutationFn: async () => {
      const asked = countedNow();
      const filters = lastRequest.current?.filters ?? [];
      const of = countOf(filters, applied.current, searched.current, merged.current);
      const resp = await client.countRows({
        connectionId: connection.id,
        schema,
        name,
        filters: [...columnFilters(filters, columnsInfo), ...searching(searched.current)],
        where: applied.current,
        merged: merged.current,
      });
      return { asked, of, rows: resp.count };
    },
    onSuccess: ({ asked, of, rows }) => {
      if (asked !== countedNow()) {
        return;
      }
      held.current = { of, rows };
      setTotal({ value: rows, exact: true } as RowCount);
      if (loaded.current) {
        loaded.current.total = Number(rows);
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
    searched.current = "";
    setSearch("");
    apply("");
  };

  const searchFor = (text: string) => {
    if (text.trim() !== searched.current) {
      searched.current = text.trim();
      firstPage();
    }
  };
  useEffect(() => {
    const timer = window.setTimeout(() => searchFor(search), TYPING_MS);
    return () => window.clearTimeout(timer);
  }, [search]);

  const merge = (on: boolean) => {
    merged.current = on;
    setFinal(on);
    firstPage();
  };

  // The grid is made anew for other columns, and sorts and filters by those of the old ones that are left.
  const laidOut = useRef({ layout, columnNames });
  useLayoutEffect(() => {
    const before = laidOut.current;
    laidOut.current = { layout, columnNames };
    if (before.layout === layout) {
      return;
    }
    held.current = null;
    recounts.current += 1;
    setMenu(null);
    setSelected([]);
    const g = grid.current?.grid();
    const last = lastRequest.current;
    if (g && last) {
      const moved = <T extends { id: string }>(items: T[]) =>
        items.flatMap((item) => {
          const to = columnNames.indexOf(before.columnNames[Number(item.id.slice(1))] ?? "");
          return to < 0 ? [] : [{ ...item, id: `c${to}` }];
        });
      g.sort = moved(last.sort);
      g.filters = moved(last.filters);
      if (documents) {
        // The page that brought a field stays the one in sight.
        g.page = last.page;
      }
    }
  }, [layout, columnNames, documents]);

  const openViewer = (cell: CellRef, edit = false) => {
    const rowIndex = shown.findIndex((r) => nameOf(r) === nameOf(cell.row));
    setViewer({
      columns: viewerColumns,
      // A row clicked as another page took its place is still the row clicked.
      rows: rowIndex < 0 ? [cell.row] : shown,
      read: drawn.read,
      rowIndex: Math.max(rowIndex, 0),
      col: cell.col,
      edit,
    });
  };
  const viewed = viewer?.rows.at(viewer.rowIndex);
  const reasonFor = (row: GridRow | undefined) =>
    row && rowState(row) === "inserted"
      ? insertReason
      : editReason || (row && rowKeyId(row) === "" ? NO_KEY : "");
  /** fixedFor is why one column of a row takes no change: a new row's key does, until it is committed. */
  const fixedFor = (row: GridRow | undefined, column: RowsViewer["columns"][number] | undefined) =>
    column
      ? fixedColumn(
          connection.engine,
          column,
          row && rowState(row) === "inserted" ? [] : relation.rowKey,
        )
      : "";
  const viewerReason =
    editReason === "" && viewed && rowState(viewed) === "deleted"
      ? "This row is marked for deletion. Keep it to edit it."
      : reasonFor(viewed) || fixedFor(viewed, viewer?.columns[viewer.col]);

  // Drawn again as a commit starts and ends, and asked at each press: a menu may be open as one starts.
  useSyncExternalStore(pending.subscribe, () => pending.sent(table));
  /** heldFor is why a row takes no change now: its own is being committed. */
  const heldFor = (row: GridRow) => (isSent(pending.sent(table), row) ? COMMITTING : "");
  /** free reports that the rows take a change now, and says why where they do not. */
  const free = (rows: GridRow[]) => {
    const held = rows.some((r) => heldFor(r) !== "");
    if (held) {
      notify(COMMITTING, "danger", 6000);
    }
    return !held;
  };

  /** edit makes a cell's new value a pending change of its row: read is the page the row was read in. */
  const edit = (row: GridRow, read: GridRow[], col: number, column: string, value: Value) => {
    if (!free([row])) {
      return false;
    }
    if (rowState(row) === "inserted") {
      pending.setInsertCell(table, insertId(row), column, value);
      return true;
    }
    const key = keyOf(row);
    const original = read.find((r) => nameOf(r) === nameOf(row));
    if (!key || !original) {
      notify(NO_KEY, "danger", 6000);
      return false;
    }
    pending.setCell(table, key, column, value, cellValue(original, col));
    return true;
  };

  const saveCell = (rowIndex: number, col: number, value: Value) => {
    const row = viewer?.rows.at(rowIndex);
    const column = viewer?.columns[col]?.name;
    if (!viewer || !row || column === undefined) {
      return false;
    }
    if (!columnNames.includes(column)) {
      notify(
        `${schema}.${name} has no column ${column} now: copy the value to keep it`,
        "danger",
        6000,
      );
      return false;
    }
    return edit(row, viewer.read, col, column, value);
  };

  const deleteRows = (rows: GridRow[]) => {
    if (!free(rows)) {
      return;
    }
    const inserts = rows.filter((r) => rowState(r) === "inserted").map(insertId);
    const keys = rows.flatMap((r) => (rowState(r) === "inserted" ? [] : (keyOf(r) ?? [])));
    if (inserts.length > 0) {
      pending.removeInserts(table, inserts);
    }
    if (keys.length > 0) {
      pending.delete(table, keys);
    }
  };
  const selectedRows = shown.filter((r) => selected.includes(nameOf(r)));
  // New rows not yet committed are removed whatever finds a stored row; nothing selected says what a deletion needs.
  const deleteReason =
    selectedRows.length > 0 && selectedRows.every((r) => rowState(r) === "inserted")
      ? insertReason
      : editReason ||
        (selectedRows.map((r) => reasonFor(r) || heldFor(r)).find((why) => why !== "") ?? "");
  const deleteSelected = () => {
    deleteRows(selectedRows);
    setSelected([]);
    const g = grid.current?.grid();
    if (g) {
      g.selectedKeys = [];
    }
  };

  /**
   * rowActions are what a cell's row takes, by what is pending for it; none where it cannot be written. The cell is
   * of the columns and the page given.
   */
  const rowActions = (
    cell: CellRef,
    { columns, read }: Pick<RowsViewer, "columns" | "read">,
  ): MenuAction[] => {
    const row = cell.row;
    if (reasonFor(row) !== "" || heldFor(row) !== "") {
      return [];
    }
    const column = columns[cell.col];
    const remove = (label: string): MenuAction => ({
      label,
      icon: faTrash,
      danger: true,
      run: () => deleteRows([row]),
    });
    // A document may lack a field, which an edit can make it: Cell.absent.
    const unset: MenuAction[] =
      documents &&
      editReason === "" &&
      column &&
      !cellAbsent(row, cell.col) &&
      fixedFor(row, column) === ""
        ? [
            {
              label: "Unset field",
              icon: faEraser,
              run: () => edit(row, read, cell.col, column.name, undefined),
            },
          ]
        : [];
    const revertRow = () => free([row]) && pending.revertRow(table, rowKeyId(row));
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
                  run: () => free([row]) && pending.revertCell(table, rowKeyId(row), column.name),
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
  /**
   * filterOf narrows the rows to those that hold a cell's value. It is undefined, and the cell's menu without it, for
   * a value that was not read or that no condition finds, and under a key pattern for all but the key.
   */
  const filterOf = ({ row, col }: CellRef): (() => void) | undefined => {
    const name = relation.columns[col]?.name ?? "";
    if ((box === keyPattern && name !== "key") || (row.__lacking && cellAbsent(row, col))) {
      return undefined;
    }
    const column = relation.columns[col] ?? { name };
    const [value, is] = [cellValue(row, col), cellClass(row, col)];
    const next = narrowed(connection.engine, box, where.trim(), column, value, is);
    return next === undefined ? undefined : () => apply(next);
  };
  const menuRow = menu?.cell.row;
  const viewedCell: CellRef | undefined =
    viewer && viewed ? { row: viewed, col: viewer.col, rowIndex: viewed.__i } : undefined;

  const filters = columnsFiltered + (condition === "" ? 0 : 1) + (searched.current === "" ? 0 : 1);
  const exported = {
    columns: viewerColumns,
    rows: shown,
    filename: `${schema}.${name}`,
    table: qualified,
    server,
    grid,
    onEvery: isFile
      ? () =>
          overCut(
            [connection],
            "export",
            () =>
              openExport({
                sql: "",
                rows: {
                  schema,
                  name,
                  sort: sortKeys(lastRequest.current?.sort ?? [], columnsInfo),
                  filters: [
                    ...columnFilters(lastRequest.current?.filters ?? [], columnsInfo),
                    ...searching(searched.current),
                  ],
                  where: applied.current,
                },
              }),
            { schema, name },
          )
      : undefined,
    everyWhy: partial || unfinished(dumped?.dump),
    edit:
      !isFile &&
      can(connection, Capability.DATA_COMPARE) &&
      (relation.kind === RelationKind.TABLE || relation.kind === RelationKind.PARTITIONED_TABLE)
        ? () =>
            setEditExport({
              open: true,
              round: editExport.round + 1,
              of: {
                connectionId: connection.id,
                schema,
                table: name,
                filters: columnFilters(lastRequest.current?.filters ?? [], columnsInfo),
                where: applied.current,
              },
            })
        : undefined,
    editWhy: relation.rowKey.some((key) => columnNames.includes(key)) ? "" : "the table has no key",
  };
  const exporting = exportTool(connection.engine, exported, 4);

  const filter = (
    <RowsFilter
      box={box}
      where={where}
      condition={condition}
      filters={filters}
      disabled={fixed}
      onType={setWhere}
      onApply={apply}
      onClear={clearFilters}
    />
  );

  const refresh: ToolbarItem = {
    id: "refresh",
    label: "Refresh rows",
    icon: faArrowsRotate,
    iconOnly: true,
    keep: 6,
    disabled: stale,
    why: stale ? STALE : undefined,
    onSelect: read,
  };
  const fileTools: ToolbarItem[] = [
    ...(wide ? [{ id: "filter", slot: filter, grow: true, basis: 16 }] : []),
    {
      id: "search",
      slot: (
        <SearchField
          value={search}
          disabled={fixed}
          why={partial}
          onType={setSearch}
          onSearch={() => searchFor(search)}
        />
      ),
      grow: true,
      basis: 12,
    },
    // A dump's rows are looked for where a table's are changed, and each says why they are not.
    ...(dumped
      ? [
          {
            id: "insert",
            label: "Insert",
            icon: faPlus,
            keep: 1,
            disabled: true,
            why: writeReason,
          },
          {
            id: "delete",
            label: "Delete",
            icon: faTrash,
            keep: 0,
            disabled: true,
            why: writeReason,
          },
        ]
      : []),
    refresh,
    exporting,
  ];
  const tableTools = (): ToolbarItem[] => [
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
    refresh,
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
    ...(fills
      ? [
          {
            id: "test-data",
            label: "Generate test data…",
            icon: faFlaskVial,
            place: "more" as const,
            disabled: fillReason !== "",
            why: fillReason || "made-up rows, added to this table",
            onSelect: () => openTestData(schema, name),
          },
        ]
      : []),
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

  const tools = isFile ? fileTools : tableTools();

  useCommands((): Command[] => {
    if (!active) {
      return [];
    }
    const group = "This table's rows";
    const detail = `${schema}.${name}`;
    return [
      ...(isFile && !stale
        ? [
            {
              id: "rows:go-to",
              group,
              label: "Go to row…",
              detail: "Ctrl+G",
              icon: faHashtag,
              keywords: "line number jump",
              run: () => goToField.current?.focus(),
            },
          ]
        : []),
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
      ...(fills && fillReason === ""
        ? [
            {
              id: "rows:test-data",
              group,
              label: "Generate test data…",
              detail,
              icon: faFlaskVial,
              keywords: "mock fake seed dummy sample fill rows",
              run: () => openTestData(schema, name),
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
    filters > 0 && none === "" ? (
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
        {condition === "" &&
          (searched.current === ""
            ? "Nothing meets the columns' filters."
            : `No column holds “${searched.current}”${columnsFiltered > 0 ? " under the columns' filters." : "."}`)}
      </EmptyState>
    ) : dumped ? (
      <EmptyState
        icon={faTable}
        title={
          none === ""
            ? "No rows"
            : dumped.table.state === DumpTableState.REFUSED
              ? "This table is not read"
              : "No rows in the file"
        }
      >
        {none || `The ${wordOf(connection)} holds ${name} with nothing in it.`}
      </EmptyState>
    ) : file ? (
      <EmptyState
        icon={faTable}
        title={file.sheet?.headerRow === 0 ? "This sheet is empty" : "No rows"}
      >
        {noRows(file)}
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
              {fills && fillReason === "" && (
                <wa-button size="s" appearance="plain" onClick={() => openTestData(schema, name)}>
                  Generate test data…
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

  const waits = dumped !== undefined && asking && !ordered && isAwaited(dumped.dump, dumped.table);
  return (
    <div ref={panel} className="rows-panel">
      {source && (
        <FileNotice
          file={source.file}
          onReopen={source.reopen}
          onClose={source.close}
          onReadAs={source.onReadAs}
        />
      )}
      {dumped && (
        <TableNotice
          dump={dumped.dump}
          table={dumped.table}
          waits={waits}
          onCancel={() => {
            const g = grid.current?.grid();
            if (g) {
              g.sort = [];
            }
            clearFilters();
          }}
        />
      )}
      {isFile && asking && !ordered && !waits && (
        <Looking connectionId={connection.id} schema={schema} name={name} onCancel={giveUp} />
      )}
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
                  {total.exact || total.counting ? "" : "~"}
                  {formatCount(total.value)}
                  {total.counting && "+"}
                </strong>{" "}
                {total.value === 1n ? "row" : "rows"}
              </span>
              {!total.exact && !total.counting && wide && (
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
        key={layout}
        ref={grid}
        rowKey={isFile ? "__i" : "__id"}
        label={`Rows of ${schema}.${name}`}
        columns={columns}
        dataSource={dataSource}
        paginate
        pageSize={pageSize}
        pageSizeOptions={sizes}
        total={counted}
        selectable={!isFile}
        locked={stale}
        pagerEnd={
          isFile && (
            <GoToRow
              ref={goToField}
              name={file ? fileName(file.file?.path ?? "") : name}
              rows={Number(rowsRead ?? 0n)}
              counting={!doneReading && (file?.error ?? "") === ""}
              ordered={ordered}
              why={stale ? STALE : ""}
              skips={skips}
              onGo={goToRow}
              onClear={showInOrder}
            />
          )
        }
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
        rowKey={rowKey}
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
          menuRow &&
          (reasonFor(menuRow) || fixedFor(menuRow, viewerColumns[menu.cell.col])) === "" &&
          rowState(menuRow) !== "deleted"
            ? (cell) => openViewer(cell, true)
            : undefined
        }
        actions={menu ? rowActions(menu.cell, { columns: viewerColumns, read: drawn.read }) : []}
        onFilter={menu ? filterOf(menu.cell) : undefined}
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
      {editExport.of && (
        <EditExportDialog
          open={editExport.open}
          round={editExport.round}
          of={editExport.of}
          onClose={() => setEditExport((last) => ({ ...last, open: false }))}
        />
      )}
      <CellViewer
        cell={viewer}
        edit={{ reason: viewerReason, onSave: saveCell }}
        menu={{
          table: qualified,
          actions: viewer && viewedCell ? rowActions(viewedCell, viewer) : [],
          onFilter: viewedCell && filterOf(viewedCell),
        }}
        onClose={() => setViewer(null)}
        onMove={(dr, dc) => setViewer((v) => v && movedCell(v, dr, dc))}
      />
    </div>
  );
}
