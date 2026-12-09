import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";

import { openSupport } from "~/components/support-dialog";
import { SupportType } from "~/gen/dbselect/report/v1/report_service_pb";
import { errorMessage, reportingClient } from "~/lib/api";
import { crashSentence, refreshReporting, reportingQuery, shownCrash } from "~/lib/reporting";

/**
 * CrashCallout tells of the newest crash not dismissed, in a strip that slides down under a screen's top bar:
 * on the screens outside the workspace, and over the workspace's tabs.
 */
export function CrashCallout() {
  const { data } = useQuery(reportingQuery);
  const dismiss = useMutation({
    mutationFn: (id: string) => reportingClient.dismissCrash({ id }),
    onSuccess: refreshReporting,
  });
  const crash = shownCrash(data);
  if (!data || !crash) return null;
  return (
    <aside className="crash-strip" aria-label="A crash of dbSelect">
      <wa-callout variant="warning" className="crash-callout">
        <span slot="icon">
          <FontAwesomeIcon icon={faTriangleExclamation} />
        </span>
        <div className="crash-callout-body">
          <span>
            {crashSentence(crash, data.items)}
            {dismiss.error && (
              <span className="field-error">
                {" "}
                It was not dismissed: {errorMessage(dismiss.error)}
              </span>
            )}
          </span>
          <div className="crash-callout-actions">
            <wa-button
              size="s"
              appearance="outlined"
              onClick={() => openSupport({ type: SupportType.BUG, crash })}
            >
              Tell us what happened
            </wa-button>
            <wa-button
              size="s"
              appearance="plain"
              loading={dismiss.isPending}
              onClick={() => !dismiss.isPending && dismiss.mutate(crash.id)}
            >
              Dismiss
            </wa-button>
          </div>
        </div>
      </wa-callout>
    </aside>
  );
}
