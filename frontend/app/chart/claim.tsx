import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import { useState } from "react";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import type { Chart } from "~/gen/dbselect/v1/chart_pb";
import { type Unclaimed, useClaim } from "~/lib/claims";
import { useSettled } from "~/lib/settled";
import { countOf } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";

const SINCE =
  "saved before dbSelect 1.3.0, the first version to note whether you or an AI client wrote a chart's statement";

/** ClaimPane asks whose a chart's statement is, beside the whole of it. */
export function ClaimPane({
  chart,
  unclaimed,
  onOpenInQuery,
}: {
  chart: Chart;
  unclaimed: Exclude<Unclaimed, "drawn">;
  onOpenInQuery: () => void;
}) {
  return (
    <section className="claim" aria-label="Whose statement this is">
      <h2>Is this statement yours?</h2>
      {unclaimed === "waits" ? (
        <p>
          The chart was {SINCE}. This database can't hold a statement to reading, so this one has
          not run. Say it's yours, and it runs as your login from now on.
        </p>
      ) : (
        <p>
          The chart was {SINCE}. An AI client may have written it, so it ran as the connection's AI
          login, which may not do all that yours can. Say it's yours, and it runs as your login from
          now on.
        </p>
      )}
      <pre className="chart-sql mono" role="region" tabIndex={0} aria-label="The statement to run">
        {chart.sql}
      </pre>
      <div className="form-actions">
        <ClaimButton key={chart.sql} chart={chart} />
        <wa-button appearance="plain" onClick={onOpenInQuery}>
          Open in a query tab
        </wa-button>
      </div>
    </section>
  );
}

/** ClaimButton takes one chart's statement for the customer's own. It stands beside the statement, and nowhere else. */
export function ClaimButton({ chart, small }: { chart: Chart; small?: boolean }) {
  const { connection } = useWorkspace();
  const claim = useClaim(connection.id);
  const settled = useSettled();
  return (
    <>
      <wa-button
        size={small ? "s" : undefined}
        variant={small ? undefined : "brand"}
        appearance={small ? "outlined" : undefined}
        disabled={!settled}
        loading={claim.isPending}
        onClick={() => settled && !claim.isPending && claim.mutate([chart])}
      >
        It's mine
      </wa-button>
      {claim.error && <ErrorCallout title="Your answer was not kept" error={claim.error} />}
    </>
  );
}

const keyOf = ({ id, sql }: Chart) => JSON.stringify([id, sql]);

/** ClaimDialog asks the same of every chart of a dashboard at once, each beside its statement. */
export function ClaimDialog({
  charts,
  open,
  onClose,
}: {
  charts: Chart[];
  open: boolean;
  onClose: () => void;
}) {
  const { connection } = useWorkspace();
  const claim = useClaim(connection.id);
  // A statement that changes while the dialog shows it is one that was not checked.
  const [checked, setChecked] = useState<ReadonlySet<string>>(new Set());
  const chosen = charts.filter((c) => checked.has(keyOf(c)));
  const close = () => {
    setChecked(new Set());
    claim.reset();
    onClose();
  };
  const check = (chart: Chart, on: boolean) => {
    const next = new Set(checked);
    if (on) {
      next.add(keyOf(chart));
    } else {
      next.delete(keyOf(chart));
    }
    setChecked(next);
  };
  return (
    <ConfirmDialog
      open={open}
      title="Which statements are yours?"
      confirmLabel={
        chosen.length === 0
          ? "None checked"
          : `${countOf(chosen.length, "statement")} ${chosen.length === 1 ? "is" : "are"} mine`
      }
      variant="brand"
      width="48rem"
      busy={claim.isPending}
      disabled={chosen.length === 0}
      onConfirm={() =>
        claim.mutate(chosen, {
          onSuccess: () => {
            notify(
              `${countOf(chosen.length, "chart")} now ${chosen.length === 1 ? "runs" : "run"} as your login`,
            );
            close();
          },
        })
      }
      onCancel={close}
    >
      <p>
        {charts.length === 1 ? "This chart was" : "These charts were"} {SINCE}. This database can't
        hold a statement to reading, so each runs as your login only once you have said it's yours.
      </p>
      {charts.length > 1 && (
        <div>
          <wa-button
            size="s"
            appearance="outlined"
            disabled={claim.isPending || chosen.length === charts.length}
            onClick={() => setChecked(new Set(charts.map(keyOf)))}
          >
            Check all {charts.length}
          </wa-button>
        </div>
      )}
      <ul className="claim-list" aria-label="Charts">
        {charts.map((c) => (
          <li key={c.id}>
            <wa-checkbox
              checked={checked.has(keyOf(c))}
              disabled={claim.isPending}
              onChange={(e) => check(c, (e.target as WaCheckbox).checked)}
            >
              {c.title}
            </wa-checkbox>
            <pre
              className="chart-sql mono"
              role="region"
              tabIndex={0}
              aria-label={`The statement of ${c.title}`}
            >
              {c.sql}
            </pre>
          </li>
        ))}
      </ul>
      {claim.error && <ErrorCallout title="Your answer was not kept" error={claim.error} />}
    </ConfirmDialog>
  );
}
