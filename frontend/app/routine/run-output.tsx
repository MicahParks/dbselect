import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import { faCircleStop } from "@fortawesome/sharp-solid-svg-icons/faCircleStop";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";

import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import type { RoutineOutput } from "~/gen/dbselect/v1/routine_pb";
import { formatDuration } from "~/lib/text";
import type { QueryRun } from "~/workspace/runs";

/** RunOutput is what a routine's last run handed back but its result sets: its value, its outputs, or its failure. */
export function RunOutput({
  run,
  name,
  onRetry,
}: {
  run: QueryRun | undefined;
  name: string;
  onRetry: () => void;
}) {
  if (!run) {
    return (
      <div className="results-state">
        <EmptyState icon={faPlay} title="Not run yet">
          Fill in the arguments, then Run. The call is shown before it runs.
        </EmptyState>
      </div>
    );
  }
  const statement = run.statements[0];
  const outputs = run.outputs ?? [];
  if (run.status === "running") {
    return (
      <div className="results-state">
        <Busy>Running {name}…</Busy>
      </div>
    );
  }
  if (run.status === "cancelled") {
    return (
      <div className="results-state">
        <EmptyState icon={faCircleStop} title="Stopped">
          Cancelled after {formatDuration(run.durationMs ?? 0)}. What it had already committed
          stays.
        </EmptyState>
      </div>
    );
  }
  const failure = run.error ?? statement?.error?.message;
  if (failure !== undefined) {
    return (
      <div className="results-state">
        <ErrorCallout
          title={statement?.unheard ? "The changes may have been kept" : `${name} failed`}
          error={failure}
          details={statement?.error}
          onRetry={onRetry}
        />
        {outputs.length > 0 && <Outputs outputs={outputs} />}
      </div>
    );
  }
  return (
    <div className="routine-output">
      <div className="result-facts">
        {statement?.commandTag && <span className="chip chip-success">{statement.commandTag}</span>}
        <span className="result-duration mono">{formatDuration(run.durationMs ?? 0)}</span>
      </div>
      {outputs.length > 0 ? (
        <Outputs outputs={outputs} />
      ) : (
        <p className="stage-note">
          {statement && statement.results.length > 0
            ? "It ran and returned no value beside its result sets."
            : "It ran and returned no value."}
        </p>
      )}
    </div>
  );
}

function Outputs({ outputs }: { outputs: RoutineOutput[] }) {
  return (
    <dl className="fact-tiles routine-outputs">
      {outputs.map((o, i) => (
        <div key={i} className="fact-tile">
          <dt className="routine-output-head">
            <span className={o.name === "" ? "eyebrow" : "insert-field-name mono"}>
              {o.name === "" ? "Returned" : o.name}
            </span>
            <span className="insert-field-type mono">{o.dataType}</span>
            {o.value && !o.value.isNull && (
              <wa-copy-button
                value={o.value.text}
                copy-label={`Copy ${o.name === "" ? "the value" : o.name}`}
              ></wa-copy-button>
            )}
          </dt>
          <dd className="mono routine-output-value">
            {o.unshown !== "" ? (
              <span className="text-quiet">Not shown: {o.unshown}</span>
            ) : o.value?.isNull !== false ? (
              <span className="cell-null">NULL</span>
            ) : (
              o.value.text
            )}
          </dd>
        </div>
      ))}
    </dl>
  );
}

/** RunMessages are the lines a routine printed, in the order they came. */
export function RunMessages({ messages }: { messages: string[] }) {
  if (messages.length === 0) {
    return (
      <div className="results-state">
        <p className="stage-note">The routine sent no message.</p>
      </div>
    );
  }
  return (
    <div className="routine-output">
      <div className="section-head">
        <h2 className="eyebrow">Messages</h2>
        <div className="section-head-actions">
          <wa-copy-button
            value={messages.join("\n")}
            copy-label="Copy the messages"
          ></wa-copy-button>
        </div>
      </div>
      <ol className="routine-messages mono" aria-label="Messages">
        {messages.map((message, i) => (
          <li key={i}>{message}</li>
        ))}
      </ol>
    </div>
  );
}
