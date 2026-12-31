import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faBan } from "@fortawesome/sharp-solid-svg-icons/faBan";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { ErrorCallout } from "~/components/error-callout";
import { countOf } from "~/lib/text";
import { running } from "~/tools/lifecycle";
import { Going } from "~/tools/run-view";
import { pairName } from "./data-plan";
import { refusalOf, unsure } from "./data-run";
import { kindNamed, type Kind } from "./data-selection";
import type { DataCompare, DataState } from "./data-store";

/** refused names the write of one row that did not go through. */
const refused: Record<Kind, string> = {
  insert: "an insert into",
  update: "an update of",
  delete: "a delete from",
};

/**
 * SyncOutcome is a sync while it writes, with the way to stop it, and why one that stopped wrote nothing: the
 * target is no longer as it was compared, or the database refused a row. A sync is one transaction, so neither
 * leaves the target changed in part.
 */
export function SyncOutcome({
  store,
  state,
  targetName,
}: {
  store: DataCompare;
  state: DataState;
  targetName: string;
}) {
  const { sync, run } = state;
  const again = (
    <wa-button size="s" appearance="outlined" onClick={() => store.again()}>
      <span slot="start">
        <FontAwesomeIcon icon={faArrowsRotate} />
      </span>
      Compare again
    </wa-button>
  );
  if (running(sync)) {
    const table = sync.writing && run.tables[sync.writing.table];
    return (
      <div className="sync-going">
        <Going label={`Writing to ${targetName}`}>
          {sync.phase === "cancelling"
            ? "Stopping: the transaction is rolled back unless it has ended…"
            : table
              ? `Writing ${pairName(table)}: ${countOf(Number(sync.writing?.rows ?? 0n), "row")} so far.`
              : `Writing the checked rows to ${targetName}…`}
        </Going>
        <wa-button
          size="s"
          variant="danger"
          appearance="outlined"
          loading={sync.phase === "cancelling"}
          onClick={() => store.stopSync()}
        >
          Stop the sync
        </wa-button>
      </div>
    );
  }
  if (sync.phase === "cancelled") {
    return (
      <wa-callout variant="neutral" role="status">
        <span slot="icon">
          <FontAwesomeIcon icon={faBan} />
        </span>
        <strong>The sync was stopped.</strong> It is one transaction: nothing was written unless it
        had already ended, and then every checked row was. Compare again to see which.
        <div className="form-actions">{again}</div>
      </wa-callout>
    );
  }
  if (sync.phase !== "failed") {
    return null;
  }
  const { error } = sync;
  const refusal = refusalOf(error);
  if (refusal?.changed) {
    return (
      <ErrorCallout
        title={`Nothing was changed: ${refusal.table || targetName} is no longer as it was compared`}
        error={error}
      >
        {again}
        <span className="callout-next">A compare reads the rows as they are now.</span>
      </ErrorCallout>
    );
  }
  if (refusal) {
    return (
      <ErrorCallout
        title={`Nothing was changed in ${targetName}: ${refused[kindNamed(refusal.kind)]} ${refusal.table} was refused`}
        error={error}
      >
        <span className="callout-next">
          {refusal.key.length > 0 && (
            <>
              The row is <strong className="mono">{refusal.key.join(", ")}</strong>.{" "}
            </>
          )}
          Untick it, or change what it breaks, and apply again.
        </span>
      </ErrorCallout>
    );
  }
  if (unsure(error)) {
    return (
      <ErrorCallout title="The sync did not say how it ended" error={error}>
        {again}
        <span className="callout-next">
          It is one transaction: every checked row was written, or none was.
        </span>
      </ErrorCallout>
    );
  }
  return <ErrorCallout title={`Nothing was changed in ${targetName}`} error={error} />;
}
