import { faCopy } from "@fortawesome/sharp-solid-svg-icons/faCopy";
import { faDownload } from "@fortawesome/sharp-solid-svg-icons/faDownload";
import { faFileExcel } from "@fortawesome/sharp-solid-svg-icons/faFileExcel";
import { faFileExport } from "@fortawesome/sharp-solid-svg-icons/faFileExport";
import { createContext, use, type RefObject } from "react";

import { notify } from "~/components/toast";
import type { Tool, ToolChoice } from "~/components/toolbar";
import { Feature } from "~/gen/dbselect/report/v1/report_service_pb";
import type { Engine } from "~/gen/dbselect/v1/connection_pb";
import { errorMessage } from "~/lib/api";
import { downloadFile } from "~/lib/download";
import { engineText, takesInserts } from "~/lib/engine";
import { countUsage } from "~/lib/reporting";
import { countOf } from "~/lib/text";
import type { GridRow } from "./cells";
import {
  heldInserts,
  heldJSON,
  resultCSV,
  resultDocuments,
  resultInserts,
  resultJSON,
  resultMarkdown,
  resultTSV,
} from "./export";
import { resultParquet, type ParquetGridColumn } from "./parquet";
import type { ResultGridHandle } from "./result-grid";
import { resultXlsx } from "./xlsx";

/** Exported is what a toolbar's Export saves or copies: the rows drawn, as the grid orders and shows them. */
export interface Exported {
  columns: ParquetGridColumn[];
  /** rows are the rows, or what makes them when a choice needs them: all of them, or the ones of the keys given. */
  rows: GridRow[] | ((keys?: number[]) => GridRow[]);
  filename: string;
  /** table is what the INSERTs name, and server the engine whose SQL they are in, where it is not the connection's. */
  table: string;
  server?: Engine;
  grid: RefObject<ResultGridHandle | null>;
  /** paged is a grid that draws a page of rows at a time: what its own CSV and copy would take of it is that page. */
  paged?: boolean;
  /** lacks is rows of which some have no such column, which a file that can leaves out of them. */
  lacks?: boolean;
  /** why is said of Export where the rows shown are not all there is to say. */
  why?: string;
  /** onExport is called once a file or a copy is made. */
  onExport?: () => void;
  /** onEvery opens the export of the rows of every page to a file, where no statement returns them. */
  onEvery?: () => void;
  /** everyWhy is why that export is off now, empty where it is not. */
  everyWhy?: string;
  /** edit opens the export of a table's rows to edit in Excel and bring back, and editWhy is why it is off. */
  edit?: () => void;
  editWhy?: string;
}

const XLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet";

/**
 * ExportAll opens the export of every row to a file, for the result an Export is drawn under: a statement the
 * binary can run again. Where nothing gives it, a table's rows or a plan, Export offers the rows shown alone.
 */
export const ExportAll = createContext<(() => void) | undefined>(undefined);

/**
 * exportTool is Export as a tool of a toolbar, so it folds under More, as a submenu, where the bar has no room:
 * CSV through the grid, an Excel workbook, JSON, Parquet, and INSERTs as files, TSV and Markdown to the clipboard, and
 * where ExportAll gives it, every row to a file. It reads that context, so it is called as a component draws.
 */
export function exportTool(engine: Engine, what: Exported, keep?: number): Tool {
  const { columns, filename, table, server = engine } = what;
  const rerun = use(ExportAll);
  const everyRow = what.onEvery ?? rerun;
  const grid = () => what.grid.current?.grid();
  const all = () => (typeof what.rows === "function" ? what.rows() : what.rows);
  /** picked is the rows selected, or all of them where none is. */
  const picked = (): GridRow[] => {
    if (what.paged && typeof what.rows === "function") {
      const keys = (grid()?.selectedKeys ?? []).map(Number);
      return keys.length > 0 ? what.rows(keys) : what.rows();
    }
    const selected = (grid()?.selectedRows ?? []) as GridRow[];
    return selected.length > 0 ? selected : all();
  };
  const selection = "selected rows, or all";
  const saves: ToolChoice[] = [
    {
      id: "csv",
      label: "Download CSV",
      onSelect: () => {
        const g = what.paged ? undefined : grid();
        if (g) {
          g.exportDataAsCsv({ fileName: `${filename}.csv` });
        } else {
          downloadFile(`${filename}.csv`, "text/csv", resultCSV(columns, all()));
        }
      },
    },
    {
      id: "xlsx",
      label: "Download Excel",
      onSelect: () => {
        try {
          const made = resultXlsx(filename, columns, all());
          downloadFile(`${filename}.xlsx`, XLSX, new Blob([made.file]));
          if (made.cut > 0) {
            notify(
              `${countOf(made.cut, "cell")} cut to Excel's 32,767 characters`,
              "warning",
              6000,
            );
          }
        } catch (error) {
          notify(`Not exported: ${errorMessage(error)}`, "danger", 6000);
        }
      },
    },
    {
      id: "json",
      label: "Download JSON",
      onSelect: () =>
        downloadFile(
          `${filename}.json`,
          "application/json",
          engineText(engine).extendedJSON
            ? resultDocuments(columns, all())
            : (what.lacks ? heldJSON : resultJSON)(columns, all()),
        ),
    },
    {
      id: "parquet",
      label: "Download Parquet",
      onSelect: () => {
        resultParquet(engine, columns, all()).then(
          ({ file, lost }) => {
            downloadFile(`${filename}.parquet`, "application/vnd.apache.parquet", file);
            if (lost !== "") {
              notify(lost, "warning", 6000);
            }
          },
          (error: unknown) => notify(`Not exported: ${errorMessage(error)}`, "danger", 6000),
        );
      },
    },
  ];
  if (takesInserts(engine)) {
    saves.push({
      id: "sql",
      label: "Download SQL",
      hint: "INSERT statements",
      onSelect: () =>
        downloadFile(
          `${filename}.sql`,
          "application/sql",
          (what.lacks ? heldInserts : resultInserts)(
            server,
            table,
            columns.map((c) => ({ ...c, dumped: server !== engine })),
            all(),
          ),
        ),
    });
  }
  const copies: ToolChoice[] = [
    {
      id: "tsv",
      label: "Copy as TSV",
      hint: selection,
      onSelect: () => {
        const rows = what.paged ? picked() : undefined;
        const copied = rows
          ? navigator.clipboard.writeText(resultTSV(columns, rows)).then(() => rows.length)
          : (grid()?.copySelectedRows() ?? Promise.resolve(0));
        void copied.then((n) => notify(`Copied ${countOf(n, "row")} as TSV`));
      },
    },
    {
      id: "markdown",
      label: "Copy as Markdown",
      hint: selection,
      onSelect: () => {
        const rows = picked();
        void navigator.clipboard
          .writeText(resultMarkdown(columns, rows))
          .then(() => notify(`Copied ${countOf(rows.length, "row")} as Markdown`));
      },
    },
  ];
  const counted = (choice: ToolChoice, icon: typeof faCopy): ToolChoice => ({
    ...choice,
    icon,
    onSelect: () => {
      countUsage(Feature.EXPORTS);
      choice.onSelect();
      what.onExport?.();
    },
  });
  return {
    id: "export",
    label: "Export",
    icon: faDownload,
    keep,
    why: what.why ?? "the rows shown",
    choices: [
      ...saves.map((choice) => counted(choice, faDownload)),
      ...copies.map((choice) => counted(choice, faCopy)),
      ...(everyRow
        ? [
            {
              id: "all",
              label: "Export all rows to file…",
              hint: what.everyWhy || (what.onEvery ? "every page" : "runs it again"),
              disabled: (what.everyWhy ?? "") !== "",
              icon: faFileExport,
              onSelect: everyRow,
            },
          ]
        : []),
      ...(what.edit
        ? [
            {
              id: "edit",
              label: "Export to edit in Excel…",
              hint: what.editWhy || "every row, to bring back",
              disabled: (what.editWhy ?? "") !== "",
              icon: faFileExcel,
              onSelect: what.edit,
            },
          ]
        : []),
    ],
  };
}
