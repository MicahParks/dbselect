import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import { faArrowRotateRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRotateRight";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { ReportJson } from "~/components/reporting";
import { openSupport } from "~/components/support-dialog";
import { notify } from "~/components/toast";
import { CrashReportSchema, SupportType } from "~/gen/dbselect/report/v1/report_service_pb";
import {
  type GetReportingResponse,
  type LocalCrash,
  type OutboxItem,
  OutboxState,
} from "~/gen/dbselect/v1/reporting_service_pb";
import { reportingClient } from "~/lib/api";
import {
  crashStateWords,
  crashWords,
  itemJson,
  itemTitle,
  messageJson,
  refreshReporting,
  waiting,
  when,
} from "~/lib/reporting";
import { SectionHead } from "./row";

/** Waiting is what waits to be sent: each item, Delete, and the way to try again now, with the last try's failure. */
export function Waiting({ response }: { response: GetReportingResponse }) {
  const items = waiting(response.items);
  const [deleting, setDeleting] = useState<OutboxItem>();
  const retry = useMutation({
    mutationFn: async () => {
      await reportingClient.retryOutbox({});
      await refreshReporting();
    },
  });
  const remove = useMutation({
    mutationFn: async (id: string) => {
      await reportingClient.deleteOutboxItem({ id });
      await refreshReporting();
    },
    onSuccess: () => {
      setDeleting(undefined);
      notify("Deleted");
    },
  });
  return (
    <section className="settings-section">
      <SectionHead title="Waiting to be sent" status={<Count n={items.length} waits />}>
        {items.length > 0 && (
          <wa-button
            size="s"
            appearance="plain"
            loading={retry.isPending}
            onClick={() => !retry.isPending && retry.mutate()}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faArrowRotateRight} />
            </span>
            Try again now
          </wa-button>
        )}
      </SectionHead>
      {items.length === 0 ? (
        <p className="report-none">Nothing waits to be sent.</p>
      ) : (
        <>
          {response.sendError && (
            <p className="report-try">
              The last try failed: <span className="mono">{response.sendError}</span>.
              {response.nextAttemptTime && <> The next is at {when(response.nextAttemptTime)}.</>}
            </p>
          )}
          <ul className="report-list" aria-label="Waiting to be sent">
            {items.map((item) => (
              <Entry key={item.id} item={item}>
                <wa-button
                  size="s"
                  appearance="plain"
                  variant="danger"
                  loading={remove.isPending && remove.variables === item.id}
                  disabled={remove.isPending}
                  onClick={() => {
                    remove.reset();
                    if (item.request.case === "support") {
                      setDeleting(item);
                    } else {
                      remove.mutate(item.id);
                    }
                  }}
                >
                  Delete
                </wa-button>
              </Entry>
            ))}
          </ul>
        </>
      )}
      {retry.error && (
        <ErrorCallout
          title="It was not tried again"
          error={retry.error}
          onRetry={() => retry.mutate()}
        />
      )}
      {remove.error && !deleting && (
        <ErrorCallout title="It was not deleted" error={remove.error} />
      )}
      <ConfirmDialog
        open={deleting !== undefined}
        title="Delete it unsent?"
        confirmLabel="Delete"
        busy={remove.isPending}
        onConfirm={() => deleting && remove.mutate(deleting.id)}
        onCancel={() => setDeleting(undefined)}
      >
        <p>
          <strong>{deleting && itemTitle(deleting)}</strong> was not sent, and its words are kept
          nowhere else.
        </p>
        {remove.error && <ErrorCallout title="It was not deleted" error={remove.error} />}
      </ConfirmDialog>
    </section>
  );
}

/** Sent is what went in the last 30 days, or the site refused. */
export function Sent({ items }: { items: OutboxItem[] }) {
  return (
    <section className="settings-section">
      <SectionHead title="Sent" status={<Count n={items.length} />} />
      {items.length === 0 ? (
        <p className="report-none">Nothing was sent in the last 30 days.</p>
      ) : (
        <ul className="report-list" aria-label="Sent">
          {items.map((item) => (
            <Entry key={item.id} item={item} />
          ))}
        </ul>
      )}
    </section>
  );
}

/** Count is how many things a list holds, in yellow where they wait on something. */
function Count({ n, waits }: { n: number; waits?: boolean }) {
  if (n === 0) {
    return null;
  }
  return <span className={waits ? "chip chip-highlight" : "chip"}>{n}</span>;
}

/** sentWords says where an item stands: queued, sent and with what key, or refused and why. */
function sentWords(item: OutboxItem): string {
  if (item.state === OutboxState.REFUSED) {
    return `Refused: ${item.refusal}`;
  }
  if (item.state === OutboxState.SENT) {
    const at = `Sent ${when(item.sendTime)}`;
    if (!item.keyed) {
      return at;
    }
    return item.identified
      ? `${at}, with your license key: support can reply to its buyer.`
      : `${at}, with a license key dbselect.app did not know.`;
  }
  return `Queued ${when(item.createTime)}`;
}

const STATE_CHIP: Partial<Record<OutboxState, { words: string; className: string }>> = {
  [OutboxState.QUEUED]: { words: "waiting", className: "chip chip-highlight" },
  [OutboxState.SENT]: { words: "sent", className: "chip chip-success" },
  [OutboxState.REFUSED]: { words: "refused", className: "chip chip-danger" },
};

/** Entry is one item of the outbox: what it is, where it stands, and its JSON. */
function Entry({ item, children }: { item: OutboxItem; children?: ReactNode }) {
  const title = itemTitle(item);
  const chip = STATE_CHIP[item.state];
  return (
    <li className="report-item">
      <div className="report-head">
        <div className="report-text">
          <strong className="report-title">{title}</strong>
          <span className="report-state">{sentWords(item)}</span>
        </div>
        {chip && (
          <span className={chip.className} aria-hidden="true">
            {chip.words}
          </span>
        )}
        {children}
      </div>
      <wa-details appearance="plain" className="report-fold">
        <span slot="summary">Show the JSON</span>
        <ReportJson label={`The JSON of ${title}`} text={itemJson(item)} />
      </wa-details>
    </li>
  );
}

/** Crashes are the crash reports kept on this machine, each with where its report stands and a way to tell of it. */
export function Crashes({ crashes, items }: { crashes: LocalCrash[]; items: OutboxItem[] }) {
  return (
    <section className="settings-section">
      <SectionHead title="Crashes on this machine" status={<Count n={crashes.length} />} />
      {crashes.length === 0 ? (
        <p className="report-none">No crash is kept.</p>
      ) : (
        <ul className="report-list" aria-label="Crashes on this machine">
          {crashes.map((crash) => {
            const title = `Crash of ${when(crash.report?.crashTime)}`;
            return (
              <li key={crash.id} className="report-item">
                <div className="report-head">
                  <div className="report-text">
                    <strong className="report-title">{title}</strong>
                    <span className="mono report-state">{crashWords(crash.report)}</span>
                    <span className="report-state">{crashStateWords(crash, items)}</span>
                  </div>
                  <wa-button
                    size="s"
                    appearance="outlined"
                    onClick={() => openSupport({ type: SupportType.BUG, crash })}
                  >
                    Tell us what happened
                  </wa-button>
                </div>
                <wa-details appearance="plain" className="report-fold">
                  <span slot="summary">Show the report</span>
                  <ReportJson
                    label={`The report of the ${title.toLowerCase()}`}
                    text={messageJson(CrashReportSchema, crash.report)}
                  />
                </wa-details>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
