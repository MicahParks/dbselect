import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";

import { ErrorCallout } from "~/components/error-callout";
import { own } from "~/lib/events";
import { formatDuration } from "~/lib/text";
import type { Signal } from "./activity";

/**
 * SignalDialog asks before a session's statement is cancelled or the session is terminated, showing who it is and
 * what it runs, and where the server refuses, why.
 */
export function SignalDialog({
  asked,
  pending,
  error,
  onSignal,
  onClose,
  onRefresh,
}: {
  asked: Signal | null;
  pending: boolean;
  error: Error | null;
  onSignal: (asked: Signal) => void;
  onClose: () => void;
  onRefresh: () => void;
}) {
  const session = asked?.session;
  return (
    <wa-dialog
      label={asked?.terminate ? "Terminate session" : "Cancel query"}
      open={asked !== null}
      light-dismiss
      onwa-after-hide={own(onClose)}
    >
      {session && (
        <div className="wa-stack wa-gap-s">
          <p style={{ margin: 0 }}>
            {asked.terminate
              ? `Session ${session.name} will be disconnected and its transaction rolled back.`
              : session.queryId
                ? `Query ${session.queryId} will be cancelled; its connection stays open.`
                : `The query running on session ${session.name} will be cancelled; the session stays connected.`}
          </p>
          <dl className="facts session-facts">
            {session.user !== "" && (
              <>
                <dt>User</dt>
                <dd className="mono">{session.user}</dd>
              </>
            )}
            {session.application !== "" && (
              <>
                <dt>Application</dt>
                <dd className="mono">{session.application}</dd>
              </>
            )}
            {session.ran !== null && (
              <>
                <dt>Running for</dt>
                <dd>{formatDuration(session.ran)}</dd>
              </>
            )}
          </dl>
          {session.query !== "" && <pre className="session-statement mono">{session.query}</pre>}
          {error && (
            <ErrorCallout
              title={
                asked.terminate ? "The session was not terminated" : "The query was not cancelled"
              }
              error={error}
            >
              <wa-button size="s" appearance="plain" onClick={onRefresh}>
                Refresh
              </wa-button>
            </ErrorCallout>
          )}
        </div>
      )}
      <wa-button slot="footer" appearance="plain" disabled={pending} onClick={onClose}>
        {asked?.terminate ? "Leave it connected" : "Leave it running"}
      </wa-button>
      <wa-button
        slot="footer"
        variant="danger"
        loading={pending}
        onClick={() => asked && onSignal(asked)}
      >
        {asked?.terminate ? "Terminate" : "Cancel the query"}
      </wa-button>
    </wa-dialog>
  );
}
