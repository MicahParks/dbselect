import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/drawer/drawer.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronUp } from "@fortawesome/sharp-solid-svg-icons/faChevronUp";
import { faEllipsisVertical } from "@fortawesome/sharp-solid-svg-icons/faEllipsisVertical";
import { faPen } from "@fortawesome/sharp-solid-svg-icons/faPen";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useEffect, useId, useMemo, useState } from "react";

import { checkJson, errorText, formatJson, looksLikeJson, type JsonLayout } from "~/editor/json";
import { JsonEditor } from "~/editor/json-editor";
import { TypeCategory, type ResultColumn } from "~/gen/dbselect/v1/result_pb";
import { own, selectedValue, typed } from "~/lib/events";
import { formatCount, lineBreak, withBreaksOf } from "~/lib/text";
import { CellMenuItems, useCellSelect, type CellActions } from "./cell-menu";
import {
  cellAbsence,
  cellAbsent,
  cellInexact,
  cellShown,
  cellText,
  rowState,
  type Rows,
} from "./cells";
import { RowList } from "./row-list";

export interface ViewerCell {
  columns: Pick<ResultColumn, "name" | "dataType" | "category">[];
  rows: Rows;
  rowIndex: number;
  col: number;
  /** edit opens the viewer straight into editing. */
  edit?: boolean;
}

export function movedCell<Cell extends ViewerCell>(cell: Cell, dr: number, dc: number): Cell {
  return {
    ...cell,
    rowIndex: Math.min(Math.max(cell.rowIndex + dr, 0), cell.rows.length - 1),
    col: Math.min(Math.max(cell.col + dc, 0), cell.columns.length - 1),
  };
}

export interface EditSupport {
  /** reason explains why editing is unavailable; empty when it is. */
  reason: string;
  /**
   * onSave takes the cell's new value: a pending change, which the table's commit writes. Undefined keeps a field
   * its document lacks absent. False is a value that was not taken: it stays in the viewer.
   */
  onSave: (rowIndex: number, col: number, value: string | null | undefined) => boolean;
}

/**
 * CellViewer is the drawer a cell opens in: its whole value, however long, to read, to copy, and where the screen
 * lets it to edit; then the rest of its row, a column a line, so a row reads top to bottom on a screen too narrow
 * to show it side to side. `menu` is the cell's menu, for a hand that has no right click.
 */
export function CellViewer({
  cell,
  onClose,
  onMove,
  edit,
  menu,
}: {
  cell: ViewerCell | null;
  onClose: () => void;
  onMove: (rowDelta: number, colDelta: number) => void;
  edit?: EditSupport;
  /** menu is what the cell's menu offers here: the screen's own actions on the row, the copies, the filter. */
  menu?: Omit<CellActions, "columns" | "onView" | "onEdit">;
}) {
  const uid = useId();
  const [layout, setLayout] = useState<JsonLayout>("format");
  const [wrap, setWrap] = useState(true);
  /** switched is the JSON switch as it was set for a cell; another cell starts from what its value holds. */
  const [switched, setSwitched] = useState<{ cell: ViewerCell; on: boolean } | null>(null);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState("");
  const [draftNull, setDraftNull] = useState(false);

  const column = cell?.columns[cell.col];
  const row = cell?.rows.at(cell.rowIndex);
  const text = cell && row ? cellText(row, cell.col) : null;
  const absent = cell !== null && row !== undefined && cellAbsent(row, cell.col);
  const inexact = cell && row ? cellInexact(row, cell.col) : "";
  const canEdit = edit !== undefined && edit.reason === "";
  // A column the engine reports no type for may hold text as well as anything.
  const textColumn =
    column?.category === TypeCategory.TEXT || column?.category === TypeCategory.UNSPECIFIED;
  const holdsJson = useMemo(() => text !== null && looksLikeJson(text), [text]);
  const json =
    column?.category === TypeCategory.JSON ||
    (textColumn && (switched?.cell === cell ? switched.on : holdsJson));

  useEffect(() => {
    setEditing(Boolean(cell?.edit) && canEdit);
    setDraft(text ?? "");
    setDraftNull(text === null && !absent);
  }, [cell, text, absent, canEdit]);

  const shown = useMemo(
    () => (text !== null && json ? formatJson(text, layout) : text),
    [text, json, layout],
  );
  const draftError = useMemo(
    () => (editing && json && !draftNull ? checkJson(draft) : null),
    [editing, json, draftNull, draft],
  );
  const readable = useMemo(() => json && text !== null && checkJson(text) === null, [json, text]);
  const laysOut = editing ? !draftNull && draftError === null : readable;

  /** lay rewrites the draft, or while nothing is being edited lays the view out. */
  const lay = (to: JsonLayout) => {
    if (editing) {
      setDraft((d) => formatJson(d, to));
    } else {
      setLayout(to);
    }
  };

  const save = () => {
    if (!cell || !edit || draftError) {
      return;
    }
    const value = draftNull
      ? null
      : absent && draft === ""
        ? undefined
        : withBreaksOf(text ?? "", draft);
    if (!edit.onSave(cell.rowIndex, cell.col, value)) {
      return;
    }
    setEditing(false);
    onClose();
  };

  const ref = cell && row ? { row, col: cell.col, rowIndex: row.__i } : undefined;
  const select = useCellSelect(ref, { columns: cell?.columns ?? [], ...menu });
  const state = row ? rowState(row) : "";

  return (
    <wa-drawer
      className="cell-viewer"
      label="Cell"
      placement="end"
      light-dismiss={!editing}
      open={cell !== null}
      onwa-after-hide={own(onClose)}
    >
      <span slot="label" className="cell-viewer-label">
        <span className="mono truncate">{column?.name}</span>
        {column && column.dataType !== "" && <span className="chip">{column.dataType}</span>}
      </span>
      <span slot="header-actions" className="cell-viewer-moves">
        <Move
          id={`${uid}up`}
          icon={faChevronUp}
          label="Previous row"
          disabled={editing || !cell || cell.rowIndex === 0}
          onClick={() => onMove(-1, 0)}
        />
        <Move
          id={`${uid}down`}
          icon={faChevronDown}
          label="Next row"
          disabled={editing || !cell || cell.rowIndex >= cell.rows.length - 1}
          onClick={() => onMove(1, 0)}
        />
        {menu && cell && (
          <>
            <wa-dropdown
              placement="bottom-end"
              onwa-select={(e) => {
                const value = selectedValue(e);
                void select(value);
                // What changes the row or the filter redraws the rows this drawer was opened on.
                if (!value.startsWith("copy")) {
                  onClose();
                }
              }}
            >
              <wa-button
                slot="trigger"
                id={`${uid}more`}
                appearance="plain"
                size="s"
                disabled={editing}
              >
                <FontAwesomeIcon icon={faEllipsisVertical} />
                <span className="wa-visually-hidden">More</span>
              </wa-button>
              <CellMenuItems cell={ref} columns={cell.columns} {...menu} />
            </wa-dropdown>
            <wa-tooltip for={`${uid}more`}>More for this cell and its row</wa-tooltip>
          </>
        )}
      </span>

      {cell && row && (
        <div className="cell-viewer-body">
          <div className="cell-meta">
            <span className="cell-meta-where">
              <span>{`Row ${cell.rowIndex + 1} of ${cell.rows.length}`}</span>
              {text !== null && <span>{`${formatCount(text.length)} characters`}</span>}
              {cellShown(row, cell.col) !== "" && (
                <span>
                  The sheet shows <strong>{cellShown(row, cell.col)}</strong>
                </span>
              )}
              {state !== "" && (
                <span className={`chip cell-state cell-state-${state}`}>
                  {state === "inserted" ? "new row" : state === "deleted" ? "deleted" : "edited"}
                </span>
              )}
            </span>
            {!editing && edit && (
              <>
                <wa-button
                  id={`${uid}edit`}
                  size="s"
                  appearance="outlined"
                  disabled={!canEdit}
                  onClick={() => setEditing(true)}
                >
                  <span slot="start">
                    <FontAwesomeIcon icon={faPen} />
                  </span>
                  Edit
                </wa-button>
                {!canEdit && <wa-tooltip for={`${uid}edit`}>{edit.reason}</wa-tooltip>}
              </>
            )}
          </div>
          {(textColumn || json || !editing) && (
            <div className="cell-tools">
              {textColumn && (
                <wa-switch
                  size="s"
                  checked={json}
                  onInput={(e) => setSwitched({ cell, on: (e.target as WaSwitch).checked })}
                >
                  JSON
                </wa-switch>
              )}
              {json && (
                <span className="cell-tools-group">
                  <wa-button
                    size="s"
                    appearance="plain"
                    disabled={!laysOut}
                    onClick={() => lay("format")}
                  >
                    Format
                  </wa-button>
                  <wa-button
                    size="s"
                    appearance="plain"
                    disabled={!laysOut}
                    onClick={() => lay("compact")}
                  >
                    Compact
                  </wa-button>
                </span>
              )}
              {(!editing || json) && (
                <wa-switch
                  size="s"
                  checked={wrap}
                  onInput={(e) => setWrap((e.target as WaSwitch).checked)}
                >
                  Wrap
                </wa-switch>
              )}
              {!editing && (
                <wa-copy-button
                  className="cell-tools-copy"
                  value={shown ?? ""}
                  disabled={text === null}
                  copy-label="Copy value"
                ></wa-copy-button>
              )}
            </div>
          )}
          {editing ? (
            <>
              {json && draftNull ? (
                <div className="cell-null">NULL</div>
              ) : json ? (
                <JsonEditor
                  key="edit"
                  value={draft}
                  onChange={setDraft}
                  onFormat={() => lay("format")}
                  wrap={wrap}
                  label={column?.name ?? "Value"}
                  error={draftError}
                  autoFocus
                />
              ) : (
                <wa-textarea
                  className="cell-editor mono-value label-hidden"
                  label={`New value of ${column?.name ?? "the cell"}`}
                  rows={10}
                  resize="auto"
                  value={draftNull ? "" : draft}
                  disabled={draftNull}
                  placeholder={draftNull ? "NULL" : ""}
                  onInput={(e) => setDraft(typed(e))}
                ></wa-textarea>
              )}
              {draftError && <p className="field-error">{errorText(draft, draftError)}</p>}
              {!draftNull && inexact !== "" && (
                <p className="form-note" role="note">
                  An edit changes more than you type: {inexact}.
                </p>
              )}
              {!draftNull && lineBreak(text ?? "") === undefined && (
                <p className="form-note">
                  This value's line breaks differ: some are CRLF, some LF. An edit makes them all
                  LF.
                </p>
              )}
              <div className="cell-edit-bar">
                <wa-switch
                  size="s"
                  checked={draftNull}
                  onInput={(e) => setDraftNull((e.target as WaSwitch).checked)}
                >
                  NULL
                </wa-switch>
                <span className="cell-edit-space"></span>
                <wa-button size="s" appearance="plain" onClick={() => setEditing(false)}>
                  Cancel
                </wa-button>
                <wa-button size="s" variant="brand" disabled={draftError !== null} onClick={save}>
                  Save
                </wa-button>
              </div>
              <p className="form-note text-quiet">
                A saved value is staged: it waits, marked, for the table's commit.
              </p>
            </>
          ) : text === null ? (
            <div className="cell-null">{cellAbsence(row, cell.col)}</div>
          ) : json ? (
            <JsonEditor
              key="view"
              value={shown ?? ""}
              wrap={wrap}
              label={column?.name ?? "Value"}
            />
          ) : (
            <pre className={"cell-value" + (wrap ? " cell-value-wrap" : "")}>{shown}</pre>
          )}
          {!editing && cell.columns.length > 1 && (
            <RowList
              cell={cell}
              row={row}
              onPick={(col) => onMove(0, col - cell.col)}
              labelledBy={`${uid}row`}
            />
          )}
        </div>
      )}
    </wa-drawer>
  );
}

function Move({
  id,
  icon,
  label,
  disabled,
  onClick,
}: {
  id: string;
  icon: IconDefinition;
  label: string;
  disabled: boolean;
  onClick: () => void;
}) {
  return (
    <>
      <wa-button id={id} appearance="plain" size="s" disabled={disabled} onClick={onClick}>
        <FontAwesomeIcon icon={icon} />
        <span className="wa-visually-hidden">{label}</span>
      </wa-button>
      <wa-tooltip for={id}>{label}</wa-tooltip>
    </>
  );
}
