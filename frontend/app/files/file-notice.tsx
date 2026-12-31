import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";

import { ErrorCallout } from "~/components/error-callout";
import { DbfDeleted, type OpenFile } from "~/gen/dbselect/v1/files_pb";
import { formatBytes, formatCount } from "~/lib/text";
import { fileName } from "./model";

/** STALE is why nothing more is read of a file that changed on disk. */
export const STALE = "The file changed on disk. Open it again to read it.";

/** leftOut is how many whole records of a dBASE file are not among its rows. */
function leftOut(file: OpenFile): bigint {
  return file.file?.dbf?.deleted === DbfDeleted.LEAVE_OUT ? (file.dbfFacts?.deletedRows ?? 0n) : 0n;
}

/**
 * FileNotice says above the grid what stops a file from being read to its end: it changed on disk since it was
 * opened, it is gone, a quote never closes, or the system refused.
 */
export function FileNotice({
  file,
  onReopen,
  onClose,
  onReadAs,
}: {
  file: OpenFile;
  onReopen: () => Promise<unknown>;
  onClose: () => void;
  onReadAs: () => void;
}) {
  const name = fileName(file.file?.path ?? "");
  const reopen = useMutation({ mutationFn: onReopen });
  if (file.changed !== "") {
    const sizes = [formatBytes(file.size), formatBytes(file.currentSize)];
    const at = file.currentModifyTime && timestampDate(file.currentModifyTime).toLocaleTimeString();
    return (
      <wa-callout variant="warning" className="file-notice" role="status">
        <span slot="icon">
          <FontAwesomeIcon icon={faTriangleExclamation} />
        </span>
        <div className="file-notice-body">
          {file.gone ? (
            <p>
              <strong>{name} is no longer on disk.</strong> The rows shown are what was read.
            </p>
          ) : (
            <p>
              <strong>{name} changed on disk</strong>
              {at && ` at ${at}`}, after it was opened
              {sizes[0] !== sizes[1] && ` (${sizes[0]}, now ${sizes[1]})`}. The rows shown are from
              before, and nothing more is read from them.
            </p>
          )}
          {file.gone ? (
            <wa-button size="s" appearance="outlined" onClick={onClose}>
              Close file
            </wa-button>
          ) : (
            <wa-button
              size="s"
              variant="brand"
              loading={reopen.isPending}
              onClick={() => reopen.mutate()}
            >
              Open it again
            </wa-button>
          )}
        </div>
        {reopen.error && <ErrorCallout title={`${name} was not opened`} error={reopen.error} />}
      </wa-callout>
    );
  }
  if (file.unclosedRow > 0n) {
    return (
      <wa-callout variant="warning" className="file-notice" role="status">
        <span slot="icon">
          <FontAwesomeIcon icon={faTriangleExclamation} />
        </span>
        <div className="file-notice-body">
          <p>
            <strong>A quote opened in row {formatCount(file.unclosedRow)} never closes</strong>, so
            everything after it is one field. The rows before it are shown.
          </p>
          <wa-button size="s" appearance="outlined" onClick={onReadAs}>
            Read as…
          </wa-button>
        </div>
      </wa-callout>
    );
  }
  const { missingMemo = "", memoColumns = [], promised = 0n } = file.dbfFacts ?? {};
  if (file.error === "" && (missingMemo !== "" || promised > file.rows + leftOut(file))) {
    return (
      <wa-callout variant="warning" className="file-notice" role="status">
        <span slot="icon">
          <FontAwesomeIcon icon={faTriangleExclamation} />
        </span>
        <div className="file-notice-body">
          {missingMemo !== "" ? (
            <p>
              <strong>
                {missingMemo} is not beside {name}
              </strong>
              , so its memo {memoColumns.length === 1 ? "column" : "columns"} (
              <span className="mono">{memoColumns.join(", ")}</span>) can't be read. Put it there,
              and open the file again.
            </p>
          ) : (
            <p>
              The header of {name} promises {formatCount(promised)} records, and the file holds{" "}
              {formatCount(file.rows + leftOut(file))} whole ones, which are shown.
            </p>
          )}
          {missingMemo !== "" && (
            <wa-button
              size="s"
              appearance="outlined"
              loading={reopen.isPending}
              onClick={() => reopen.mutate()}
            >
              Open it again
            </wa-button>
          )}
        </div>
        {reopen.error && <ErrorCallout title={`${name} was not opened`} error={reopen.error} />}
      </wa-callout>
    );
  }
  if (file.error !== "") {
    return <ErrorCallout title={`${name} was not read to its end`} error={new Error(file.error)} />;
  }
  return null;
}
