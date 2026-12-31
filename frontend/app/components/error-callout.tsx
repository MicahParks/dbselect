import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import type WaCallout from "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faArrowRotateRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRotateRight";
import { faCircleExclamation } from "@fortawesome/sharp-solid-svg-icons/faCircleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { Fragment, type ReactNode } from "react";

import type { QueryError } from "~/gen/dbselect/v1/result_pb";
import { errorMessage, queryErrorOf } from "~/lib/api";
import { formatCount } from "~/lib/text";

/** inSight scrolls a dialog to its failure: a dialog's button is always in sight, and its last lines may not be. */
function inSight(callout: WaCallout | null) {
  if (callout?.closest("wa-dialog")) {
    requestAnimationFrame(() => callout.scrollIntoView({ block: "nearest" }));
  }
}

/**
 * ErrorCallout shows a failure where it happened: what was being done, the database's or the server's own words,
 * its code, detail, and hint when the server attached them, a way to copy all of it, and a way to try again
 * where trying again can help. `children` are what else can be done about it.
 */
export function ErrorCallout({
  title,
  error,
  details,
  onRetry,
  retrying,
  children,
}: {
  title: string;
  error: unknown;
  /** details are the database's own, where they came beside the error and not within it. */
  details?: QueryError;
  /** onRetry does again what failed. */
  onRetry?: () => void;
  retrying?: boolean;
  children?: ReactNode;
}) {
  const qe = details ?? queryErrorOf(error);
  const message = errorMessage(error);
  return (
    <wa-callout ref={inSight} variant="danger" className="error-callout" role="alert">
      <span slot="icon">
        <FontAwesomeIcon icon={faCircleExclamation} />
      </span>
      <div className="error-callout-head">
        <strong>{title}</strong>
        <wa-copy-button
          className="error-callout-copy"
          value={copyText(title, message, qe)}
          copy-label="Copy the error"
        ></wa-copy-button>
      </div>
      <div className="mono error-callout-message">{message}</div>
      {qe && <QueryErrorDetails error={qe} />}
      {(onRetry || children) && (
        <div className="error-callout-actions">
          {onRetry && (
            <wa-button
              size="s"
              variant="danger"
              appearance="outlined"
              loading={retrying}
              onClick={onRetry}
            >
              <span slot="start">
                <FontAwesomeIcon icon={faArrowRotateRight} />
              </span>
              Try again
            </wa-button>
          )}
          {children}
        </div>
      )}
    </wa-callout>
  );
}

function copyText(title: string, message: string, qe: QueryError | undefined): string {
  const lines = [title, message];
  if (qe?.code) lines.push(`Code: ${qe.code}`);
  if (qe?.detail) lines.push(`Detail: ${qe.detail}`);
  if (qe?.hint) lines.push(`Hint: ${qe.hint}`);
  if (qe?.where) lines.push(`Where: ${qe.where}`);
  return lines.join("\n");
}

function QueryErrorDetails({ error }: { error: QueryError }) {
  return (
    <dl className="query-error-details">
      {error.row > 0n && (
        <>
          <dt>Row</dt>
          <dd>{formatCount(error.row)}</dd>
        </>
      )}
      {error.applied > 0 && (
        <>
          <dt>Applied before it</dt>
          <dd>
            {error.applied}{" "}
            {error.applied === 1 ? "statement, which stays" : "statements, which stay"}
          </dd>
        </>
      )}
      {error.code && (
        <>
          <dt>Code</dt>
          <dd className="mono">{error.code}</dd>
        </>
      )}
      {error.detail && (
        <>
          <dt>Detail</dt>
          <dd>{error.detail}</dd>
        </>
      )}
      {error.hint && (
        <>
          <dt>Hint</dt>
          <dd>{error.hint}</dd>
        </>
      )}
      {error.parameters.length > 0 && (
        <>
          <dt>Sent as parameters</dt>
          <dd>
            {error.parameters.map((p, i) => (
              <Fragment key={p.name}>
                {i > 0 && ", "}
                <code>{p.sentAs}</code> is <code>:{p.name}</code>
              </Fragment>
            ))}
          </dd>
        </>
      )}
      {error.where && (
        <>
          <dt>Where</dt>
          <dd className="mono">{error.where}</dd>
        </>
      )}
    </dl>
  );
}
