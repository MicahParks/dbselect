import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faPause } from "@fortawesome/sharp-solid-svg-icons/faPause";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";

import { BackupTableNotice } from "~/backup/table-notice";
import { wordOf } from "~/files/kinds";
import { Busy } from "~/components/feedback";
import { type Dump, DumpState, type DumpTable } from "~/gen/dbselect/v1/dump_pb";
import { formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import {
  bareName,
  brokeAt,
  cutByFile,
  isBroken,
  nameOf,
  percentOf,
  standingOf,
  waitingFor,
} from "./model";
import { useDumpActions } from "./reading";

/** DumpCallout says over what is shown of a dump that not all of it is there, and why. */
export function DumpCallout({
  variant,
  children,
  action,
}: {
  variant: "danger" | "warning";
  children: ReactNode;
  action?: ReactNode;
}) {
  return (
    <wa-callout variant={variant} className="file-notice" role="status">
      <span slot="icon">
        <FontAwesomeIcon icon={faTriangleExclamation} />
      </span>
      <div className="file-notice-body">
        <div className="dump-callout-words">{children}</div>
        {action}
      </div>
    </wa-callout>
  );
}

/** DumpChanged says that a dump is no longer on disk as it was opened, and reads it again. */
export function DumpChanged({ dump }: { dump: Dump }) {
  const { reopen, reopening, close } = useDumpActions(useWorkspace().connection);
  return (
    <DumpCallout
      variant="warning"
      action={
        dump.gone ? (
          <wa-button size="s" appearance="outlined" onClick={close}>
            Close file
          </wa-button>
        ) : (
          <wa-button size="s" variant="brand" loading={reopening} onClick={reopen}>
            Open it again
          </wa-button>
        )
      }
    >
      {dump.gone ? (
        <p>
          <strong>{nameOf(dump)} is no longer on disk.</strong> What is shown is what was read of
          it.
        </p>
      ) : (
        <p>
          <strong>{nameOf(dump)} changed on disk</strong> after it was opened. What is shown is from
          before, and nothing more is read from it.
        </p>
      )}
    </DumpCallout>
  );
}

/**
 * TableNotice says over a dump's table where the read has left it: cut short, not reached, stopped in. waits is what
 * is asked of a table that is still being read, which is answered once it is read whole, and onCancel gives it up.
 */
export function TableNotice({
  dump,
  table,
  waits,
  onCancel,
}: {
  dump: Dump;
  table: DumpTable;
  waits: boolean;
  onCancel: () => void;
}) {
  const { setReading, setting } = useDumpActions(useWorkspace().connection);
  const name = <span className="mono">{table.name}</span>;
  const standing = standingOf(dump, table);
  if (dump.changed !== "") {
    return <DumpChanged dump={dump} />;
  }
  if (dump.backup && !(isBroken(dump) && standing === "cut")) {
    return <BackupTableNotice table={table} />;
  }
  if (isBroken(dump)) {
    const damaged =
      dump.state === DumpState.DAMAGED ? (
        <>
          {nameOf(dump)} can't be read past {brokeAt(dump)}%: {dump.error}.
        </>
      ) : null;
    const itsFile = table.error === "" ? null : `${table.error.replace(/^i/, "I")}.`;
    return (
      <DumpCallout variant="danger">
        {standing === "cut" ? (
          <p>
            <strong>
              {name} stops at row {formatCount(table.rows)}.
            </strong>{" "}
            {damaged ??
              itsFile ??
              `The ${wordOf(dump)} is cut short here, and the rows after it are not in the file.`}{" "}
            What is here is shown in the file's order: a filter, a sort, a search, or an export
            would answer from a part of it.
          </p>
        ) : standing === "missing" ? (
          <p>
            <strong>{name} has no rows here.</strong>{" "}
            {damaged ?? itsFile ?? "The dump is cut short before them."}
          </p>
        ) : (
          <p>
            <strong>
              {damaged ??
                (cutByFile(dump)
                  ? "The dump is cut short in another table."
                  : "The dump is cut short after this table.")}
            </strong>{" "}
            {name} was read whole.
          </p>
        )}
      </DumpCallout>
    );
  }
  if (standing === "stopped" || (standing === "unreached" && dump.state === DumpState.STOPPED)) {
    return (
      <wa-callout variant="warning" className="file-notice" role="status">
        <span slot="icon">
          <FontAwesomeIcon icon={faPause} />
        </span>
        <div className="file-notice-body">
          <p>
            {standing === "stopped" ? (
              <>
                <strong>Reading was stopped inside {name}.</strong> {formatCount(table.rows)} rows
                are shown; the file holds more.
              </>
            ) : (
              <>
                <strong>Reading was stopped before {name}'s rows.</strong> They are further on in
                the file.
              </>
            )}
          </p>
          <wa-button
            size="s"
            appearance="outlined"
            loading={setting}
            onClick={() => setReading(true)}
          >
            Read the rest
          </wa-button>
        </div>
      </wa-callout>
    );
  }
  if (waits) {
    return (
      <div className="dump-wait">
        <Busy>{waitingFor(dump, [table.name])}</Busy>
        <wa-button size="s" appearance="outlined" onClick={onCancel}>
          Cancel
        </wa-button>
      </div>
    );
  }
  if (standing === "unreached") {
    return (
      <div className="dump-wait">
        <div>
          <Busy timed={false}>{table.name}'s rows are not reached yet</Busy>
          <p className="stage-note">
            The read is at {percentOf(dump)}% of the file
            {dump.reading !== "" && (
              <>
                , in <span className="mono">{bareName(dump.reading)}</span>
              </>
            )}
            . A dump is read from its start: there is no way to jump ahead.
          </p>
        </div>
      </div>
    );
  }
  return null;
}
