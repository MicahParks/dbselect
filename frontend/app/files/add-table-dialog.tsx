import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { create } from "@bufbuild/protobuf";
import { useState } from "react";

import { type DataFile, DataFileSchema, JsonRows, type OpenFile } from "~/gen/dbselect/v1/files_pb";
import { own, typed } from "~/lib/events";
import { addedNameProblem, nameFor } from "./add-table";
import { fileName, kindOf, rangeProblem } from "./model";
import { ReadAsFrame } from "./read-as-frame";
import { ArrayOptions } from "./read-as-json";
import { RangeFields, SheetPreview } from "./read-as-sheet";

interface AddTableProps {
  file: OpenFile;
  /** among is the file as the connection has it, with the tables added to it before. */
  among: DataFile | undefined;
  onClose: () => void;
  onAdd: (name: string, as: DataFile) => Promise<unknown>;
}

/** addsFrom is what a table can be read from in a file beside its own, empty where nothing is. */
export function addsFrom(file: OpenFile): "" | "a range" | "an array inside" {
  if (kindOf(file) === "sheet") {
    return "a range";
  }
  return file.arrays.length > 0 ? "an array inside" : "";
}

/** AddTableDialog reads another table out of a file: a range of a workbook's sheet, or an array inside a JSON file. */
export function AddTableDialog({ open, ...props }: AddTableProps & { open: boolean }) {
  const { file, onClose } = props;
  const sheet = kindOf(file) === "sheet";
  const name = fileName(file.file?.path ?? "");
  return (
    <wa-dialog
      label={sheet ? `Add a table from ${file.sheet?.name} of ${name}` : `Add a table from ${name}`}
      open={open}
      onwa-after-hide={own(onClose)}
      style={{ "--width": "44rem" }}
    >
      {open && (sheet ? <FromSheet {...props} /> : <FromJson {...props} />)}
    </wa-dialog>
  );
}

/** useTableName is a table's name, which follows what the table is read from until it is typed. */
function useTableName(from: string, { among }: AddTableProps) {
  const [named, setNamed] = useState<string>();
  const name = named ?? nameFor(from);
  const wrong = from === "" && named === undefined ? "" : addedNameProblem(among, name);
  const field = (
    <wa-input
      label="Name"
      autocomplete="off"
      spellcheck={false}
      value={name}
      onInput={(e) => setNamed(typed(e))}
    >
      <span slot="hint">
        {wrong !== "" ? (
          <span className="field-error">{wrong}</span>
        ) : (
          "It follows the file's name in the name of the table."
        )}
      </span>
    </wa-input>
  );
  return { name: name.trim(), valid: name.trim() !== "" && wrong === "", field };
}

function FromSheet(props: AddTableProps) {
  const { file, onClose, onAdd } = props;
  const names = file.sheetFacts?.names ?? [];
  const [cells, setCells] = useState("");
  const range = cells.trim();
  const wrong = rangeProblem(range, names);
  const { name, valid, field } = useTableName(wrong === "" ? range : "", props);
  const asked = create(DataFileSchema, {
    path: file.file?.path ?? "",
    workbook: { sheets: [{ name: file.sheet?.name ?? "", ...(wrong === "" ? { range } : {}) }] },
  });
  return (
    <ReadAsFrame
      adds
      shown={asked}
      asked={asked}
      valid={wrong === "" && range !== "" && valid}
      previews={wrong === ""}
      count={false}
      preview={(preview) => <SheetPreview preview={preview} header={0} rows={1} />}
      onClose={onClose}
      onRead={(as) => onAdd(name, as)}
    >
      <RangeFields value={cells} names={names} wrong={wrong} onChange={setCells} />
      {field}
    </ReadAsFrame>
  );
}

function FromJson(props: AddTableProps) {
  const { file, onClose, onAdd } = props;
  const [path, setPath] = useState(file.arrays[0]?.path ?? "");
  const { name, valid, field } = useTableName(path, props);
  const asked = create(DataFileSchema, {
    path: file.file?.path ?? "",
    json: { rows: JsonRows.INSIDE, path },
  });
  return (
    <ReadAsFrame
      adds
      shown={asked}
      asked={asked}
      valid={path !== "" && valid}
      onClose={onClose}
      onRead={(as) => onAdd(name, as)}
    >
      <wa-select
        className="mono-value"
        label="Array"
        value={path}
        onInput={(e) => setPath(String((e.target as WaSelect).value))}
      >
        <ArrayOptions arrays={file.arrays} />
      </wa-select>
      {field}
    </ReadAsFrame>
  );
}
