import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faBracketsCurly } from "@fortawesome/sharp-solid-svg-icons/faBracketsCurly";
import { faCopy } from "@fortawesome/sharp-solid-svg-icons/faCopy";
import { faEye } from "@fortawesome/sharp-solid-svg-icons/faEye";
import { faFileCsv } from "@fortawesome/sharp-solid-svg-icons/faFileCsv";
import { faFilter } from "@fortawesome/sharp-solid-svg-icons/faFilter";
import { faHeading } from "@fortawesome/sharp-solid-svg-icons/faHeading";
import { faPen } from "@fortawesome/sharp-solid-svg-icons/faPen";
import { faQuoteLeft } from "@fortawesome/sharp-solid-svg-icons/faQuoteLeft";
import { faTableRows } from "@fortawesome/sharp-solid-svg-icons/faTableRows";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { notify } from "~/components/toast";
import { useRowsEngine } from "~/dump/model";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import type { ResultColumn } from "~/gen/dbselect/v1/result_pb";
import { engineText, speaksSql, takesInserts } from "~/lib/engine";
import { own, selectedValue } from "~/lib/events";
import { filledColumns, noted, storedLiteral, type StoredColumn } from "~/lib/sql-literal";
import { useWorkspace } from "~/workspace/context";
import { cellAbsent, cellClass, cellInexact, cellText, type GridRow } from "./cells";
import { rowCSV, rowDocument, rowInsert, rowJSON } from "./export";
import type { CellRef } from "./result-grid";

export interface MenuState {
  cell: CellRef;
  x: number;
  y: number;
}

/** MenuAction is an item a screen adds for the cell under the pointer. */
export interface MenuAction {
  label: string;
  icon?: IconDefinition;
  /** danger marks an action that takes something away. */
  danger?: boolean;
  run: () => void;
}

/** CellActions is what a cell's menu offers, wherever the menu is drawn: at the pointer, or in the cell viewer. */
export interface CellActions {
  columns: (Pick<ResultColumn, "name" | "category" | "dataType"> & StoredColumn)[];
  /** table qualifies INSERT statements; without it the placeholder "table" is used. */
  table?: string;
  onView?: (cell: CellRef) => void;
  /** onFilter narrows the rows to those that hold the cell's value, where a condition finds them. */
  onFilter?: () => void;
  onEdit?: (cell: CellRef) => void;
  actions?: MenuAction[];
}

function Icon({ icon }: { icon: IconDefinition }) {
  return <FontAwesomeIcon slot="icon" icon={icon} fixedWidth />;
}

/** returnsIn warns of carriage returns that a statement holds as they are: an editor ends every line alike. */
const returnsIn = (sql: string) =>
  sql.includes("\r") ? ". It has carriage returns, which an editor leaves out" : "";

/**
 * useCellSelect is what choosing one of CellMenuItems' items does to a cell: open it, change it through the
 * screen's own actions, or copy it or its row.
 */
export function useCellSelect(
  cell: CellRef | undefined,
  { columns, table, onView, onFilter, onEdit, actions = [] }: CellActions,
) {
  const { connection } = useWorkspace();
  const { engine } = connection;
  const column = cell ? columns[cell.col] : undefined;
  const server = useRowsEngine(connection);
  const dumped = server !== engine;
  return async (action: string) => {
    if (!cell || !column) {
      return;
    }
    const row: GridRow = cell.row;
    const value = cellText(row, cell.col);
    const copy = async (text: string, what: string) => {
      await navigator.clipboard.writeText(text);
      notify(`Copied ${what}`);
    };
    const added = /^action-(\d+)$/.exec(action);
    if (added) {
      actions[Number(added[1])]?.run();
      return;
    }
    switch (action) {
      case "view":
        onView?.(cell);
        break;
      case "edit":
        onEdit?.(cell);
        break;
      case "copy":
        await copy(value ?? "", "the value");
        break;
      case "copy-literal": {
        const literal = storedLiteral(
          server,
          { ...column, dumped },
          { text: value, class: cellClass(row, cell.col), inexact: cellInexact(row, cell.col) },
        );
        const why = literal.inexact ? `, not exact: ${literal.inexact}` : "";
        await copy(noted(literal), "the value as a SQL literal" + why + returnsIn(literal.sql));
        break;
      }
      case "copy-json":
        await copy(
          engineText(engine).extendedJSON ? rowDocument(columns, row) : rowJSON(columns, row),
          "the row as JSON",
        );
        break;
      case "copy-csv":
        await copy(rowCSV(columns, row), "the row as CSV");
        break;
      case "copy-insert": {
        const of = columns.map((c) => ({ ...c, dumped }));
        const { sql, inexact } = rowInsert(server, table ?? "table", of, row);
        const filled = filledColumns(server, columns).join(", ");
        await copy(
          sql,
          "the row as an INSERT" +
            (filled ? ` without ${filled}, which the server fills` : "") +
            (inexact ? ". A comment in it marks a value that is not exact" : "") +
            returnsIn(sql),
        );
        break;
      }
      case "copy-column":
        await copy(column.name, "the column name");
        break;
      case "filter":
        onFilter?.();
        break;
    }
  };
}

/**
 * CellMenuItems are the items of a cell's menu, in the order a hand reaches for them: open it, what the screen
 * does to it or its row, copy it, copy its row, filter by it.
 */
export function CellMenuItems({
  cell,
  columns,
  onView,
  onFilter,
  onEdit,
  actions = [],
}: CellActions & { cell: CellRef | undefined }) {
  const { engine } = useWorkspace().connection;
  const column = cell ? columns[cell.col] : undefined;
  const value = cell ? cellText(cell.row, cell.col) : null;
  const missing = cell && engine === Engine.DYNAMODB && cellAbsent(cell.row, cell.col);
  const opens = onView !== undefined || onEdit !== undefined || actions.length > 0;
  return (
    <>
      {onView && (
        <wa-dropdown-item value="view">
          <Icon icon={faEye} />
          View value
        </wa-dropdown-item>
      )}
      {onEdit && (
        <wa-dropdown-item value="edit">
          <Icon icon={faPen} />
          Edit value…
        </wa-dropdown-item>
      )}
      {actions.map((action, i) => (
        <wa-dropdown-item
          key={action.label}
          value={`action-${i}`}
          variant={action.danger ? "danger" : undefined}
        >
          {action.icon && <Icon icon={action.icon} />}
          {action.label}
        </wa-dropdown-item>
      ))}
      {opens && <wa-divider></wa-divider>}
      <wa-dropdown-item value="copy" disabled={value === null}>
        <Icon icon={faCopy} />
        Copy value
      </wa-dropdown-item>
      {speaksSql(engine) && (
        <wa-dropdown-item value="copy-literal">
          <Icon icon={faQuoteLeft} />
          Copy as SQL literal
        </wa-dropdown-item>
      )}
      <wa-dropdown-item value="copy-column">
        <Icon icon={faHeading} />
        Copy column name
      </wa-dropdown-item>
      <wa-divider></wa-divider>
      <wa-dropdown-item value="copy-json">
        <Icon icon={faBracketsCurly} />
        Copy row as JSON
      </wa-dropdown-item>
      <wa-dropdown-item value="copy-csv">
        <Icon icon={faFileCsv} />
        Copy row as CSV
      </wa-dropdown-item>
      {takesInserts(engine) && (
        <wa-dropdown-item value="copy-insert">
          <Icon icon={faTableRows} />
          Copy row as INSERT
        </wa-dropdown-item>
      )}
      {onFilter && (
        <>
          <wa-divider></wa-divider>
          <wa-dropdown-item value="filter">
            <Icon icon={faFilter} />
            {`Filter where ${column?.name ?? ""} ${value !== null ? "= this" : missing ? "IS MISSING" : "IS NULL"}`}
          </wa-dropdown-item>
        </>
      )}
    </>
  );
}

export interface CellMenuProps extends CellActions {
  state: MenuState | null;
  onClose: () => void;
  onView: (cell: CellRef) => void;
}

/** CellMenu is the right-click menu for a grid cell, anchored to the pointer through a zero-size trigger. */
export function CellMenu({ state, onClose, ...actions }: CellMenuProps) {
  const cell = state?.cell;
  const select = useCellSelect(cell, actions);
  return (
    <wa-dropdown
      open={state !== null}
      placement="bottom-start"
      onwa-hide={own(onClose)}
      onwa-select={(e) => void select(selectedValue(e))}
    >
      <span
        slot="trigger"
        aria-hidden="true"
        style={{
          position: "fixed",
          left: state?.x ?? 0,
          top: state?.y ?? 0,
          width: 0,
          height: 0,
          display: "block",
        }}
      ></span>
      <CellMenuItems cell={cell} {...actions} />
    </wa-dropdown>
  );
}
