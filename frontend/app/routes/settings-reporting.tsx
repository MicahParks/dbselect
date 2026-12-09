import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faCircleInfo } from "@fortawesome/sharp-solid-svg-icons/faCircleInfo";
import { faRotate } from "@fortawesome/sharp-solid-svg-icons/faRotate";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { NeverSent, ReportingSwitches, WhatIsSent } from "~/components/reporting";
import { notify } from "~/components/toast";
import { queryClient, reportingClient } from "~/lib/api";
import {
  chooseReporting,
  gone,
  refreshReporting,
  reportingQuery,
  unanswered,
  waiting,
} from "~/lib/reporting";
import { Crashes, Sent, Waiting } from "~/settings/reports";
import { SectionHead, SettingsHead } from "~/settings/row";

export async function clientLoader() {
  await queryClient.fetchQuery(reportingQuery).catch(() => undefined);
  return null;
}

/** While something waits, the page asks again this often, so a send is seen as it lands. */
const WATCH_MS = 2000;

const LEAD =
  "Crash reports and usage analytics go to dbselect.app alone, and the list of versions comes from it, each only while its switch is on. A bug report or a feature request goes when you press Send.";

/** SettingsReporting is the Privacy page: what dbSelect sends, the choice of it, and all that waits, went, or is kept. */
export default function SettingsReporting() {
  const { data, error, isFetching, refetch } = useQuery({
    ...reportingQuery,
    refetchInterval: (query) =>
      query.state.data && waiting(query.state.data.items).length > 0 ? WATCH_MS : false,
  });
  // A switch keeps the side it was flipped to. A save that failed draws them all again, as they are saved.
  const [failures, setFailures] = useState(0);
  const [saves, setSaves] = useState(0);
  const choose = useMutation({
    mutationFn: chooseReporting,
    onSuccess: () => {
      setSaves((n) => n + 1);
      notify("Saved");
    },
    onError: () => setFailures((n) => n + 1),
  });
  const reset = useMutation({
    mutationFn: async () => {
      await reportingClient.resetInstallId({});
      await refreshReporting();
    },
    onSuccess: () => notify("A new install ID"),
  });
  const reporting = data?.reporting;
  if (!data || !reporting) {
    return (
      <div className="settings-body">
        <SettingsHead title="Privacy">{LEAD}</SettingsHead>
        {error ? (
          <ErrorCallout
            title="Reporting could not be read"
            error={error}
            onRetry={() => void refetch()}
            retrying={isFetching}
          />
        ) : (
          <Busy>Reading what is sent…</Busy>
        )}
      </div>
    );
  }
  return (
    <div className="settings-body">
      <SettingsHead title="Privacy">{LEAD}</SettingsHead>
      {unanswered(reporting) && (
        <wa-callout variant="neutral">
          <span slot="icon">
            <FontAwesomeIcon icon={faCircleInfo} />
          </span>
          Not chosen yet: nothing is counted, sent, or downloaded until a switch here or the
          reporting screen's Continue saves a choice.
        </wa-callout>
      )}
      <section className="settings-section" data-busy={choose.isPending}>
        <SectionHead
          title="What dbSelect sends"
          status={choose.isPending && <Busy timed={false}>Saving…</Busy>}
        />
        <ReportingSwitches
          key={failures}
          choice={reporting}
          disabled={choose.isPending}
          flash={saves}
          onChange={choose.mutate}
        />
      </section>
      {choose.error && (
        <ErrorCallout
          title="The choice was not saved"
          error={choose.error}
          onRetry={() => choose.mutate(choose.variables)}
        />
      )}
      <NeverSent />
      <WhatIsSent />
      <section className="settings-section">
        <SectionHead title="This install" />
        <dl className="facts install-facts">
          <dt>Install ID</dt>
          <dd>
            {reporting.installId ? (
              <span className="install-id">
                <span key={reporting.installId} className="mono install-id-value">
                  {reporting.installId}
                </span>
                <wa-button
                  size="s"
                  appearance="outlined"
                  loading={reset.isPending}
                  onClick={() => !reset.isPending && reset.mutate()}
                >
                  <span slot="start">
                    <FontAwesomeIcon icon={faRotate} />
                  </span>
                  Reset ID
                </wa-button>
              </span>
            ) : (
              <span className="text-quiet">None while usage analytics are off.</span>
            )}
          </dd>
          <dt>Reports folder</dt>
          <dd>
            <span className="mono">{reporting.dir}</span>
            {!reporting.sends && <div className="text-quiet">This build sends nothing.</div>}
          </dd>
        </dl>
        {reset.error && (
          <ErrorCallout
            title="The install ID was not reset"
            error={reset.error}
            onRetry={() => reset.mutate()}
          />
        )}
      </section>
      <Waiting response={data} />
      <Sent items={gone(data.items)} />
      <Crashes crashes={data.crashes} items={data.items} />
    </div>
  );
}
