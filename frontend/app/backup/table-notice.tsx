import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faCircleInfo } from "@fortawesome/sharp-solid-svg-icons/faCircleInfo";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { DumpCallout } from "~/dump/table-notice";
import type { DumpTable } from "~/gen/dbselect/v1/dump_pb";
import { countOf } from "~/lib/text";
import { sentence } from "./words";

/** BackupTableNotice says over a backup's table what of it is not as the server would have it. */
export function BackupTableNotice({ table }: { table: DumpTable }) {
  return (
    <>
      {table.doubt !== "" && (
        <DumpCallout variant="warning">
          <p>
            <strong>
              <span className="mono">{table.name}</span> may not be as a restore would give it.
            </strong>{" "}
            {table.doubt}
          </p>
        </DumpCallout>
      )}
      {table.leftColumns.length > 0 && (
        <wa-callout variant="neutral" className="file-notice" role="status">
          <span slot="icon">
            <FontAwesomeIcon icon={faCircleInfo} />
          </span>
          <div className="file-notice-body">
            <div className="dump-callout-words">
              <p>
                {countOf(table.leftColumns.length, "column is", "columns are")} not shown:{" "}
                {table.leftColumns.map((c, i) => (
                  <span key={c.name}>
                    {i > 0 && " "}
                    <span className="mono">{c.name}</span>. {sentence(c.why)}
                  </span>
                ))}
              </p>
            </div>
          </div>
        </wa-callout>
      )}
    </>
  );
}
