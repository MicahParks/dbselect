import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { type UseQueryResult, useMutation, useQuery } from "@tanstack/react-query";
import { type ReactNode, useState, useSyncExternalStore } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { ReportJson } from "~/components/reporting";
import { notify } from "~/components/toast";
import {
  BuildSchema,
  CrashReportSchema,
  PlatformSchema,
  type SupportMessage,
  SupportType,
} from "~/gen/dbselect/report/v1/report_service_pb";
import type { LocalCrash, OutboxItem } from "~/gen/dbselect/v1/reporting_service_pb";
import { reportingClient } from "~/lib/api";
import { autofocus } from "~/lib/autofocus";
import { onCtrlEnter, own, typed } from "~/lib/events";
import { listenerSet } from "~/lib/listeners";
import { useLicense } from "~/lib/license";
import {
  crashTitle,
  messageJson,
  refreshReporting,
  sentNotice,
  settled,
  SUPPORT_URL,
  when,
} from "~/lib/reporting";

const TITLE_MAX = 200;
const TEXT_MAX = 20_000;

/** An Opening is what the form opens on: a bug report or a feature request, and the crash it tells of. */
export type Opening = { type: SupportType; crash?: LocalCrash };

// The one form is the root's; the app menu, the crash callout, and Settings, Privacy open it.
let opening: Opening | undefined;
let open = false;
let opens = 0;
const listeners = listenerSet();

export function openSupport(next: Opening) {
  opening = next;
  open = true;
  opens += 1;
  listeners.notify();
}

function closeSupport() {
  open = false;
  listeners.notify();
}

/** SupportDialog is the form a bug report or a feature request is written in, sent to dbselect.app on Send. */
export function SupportDialog() {
  const shown = useSyncExternalStore(listeners.subscribe, () => opening);
  const isOpen = useSyncExternalStore(listeners.subscribe, () => open);
  const count = useSyncExternalStore(listeners.subscribe, () => opens);
  // The dialog is drawn shut before its first opening: one drawn already open shows without its events or its motion.
  return (
    <wa-dialog
      label={shown?.type === SupportType.FEATURE ? "Request a feature" : "Report a bug"}
      className="support-dialog"
      open={isOpen}
      onwa-after-hide={own(closeSupport)}
    >
      {shown && <SupportForm key={count} opening={shown} />}
    </wa-dialog>
  );
}

const HINTS: Record<SupportType, string> = {
  [SupportType.UNSPECIFIED]: "",
  [SupportType.BUG]: "What you did, what happened, and what you expected.",
  [SupportType.FEATURE]: "What you would like dbSelect to do, and why.",
};

function SupportForm({ opening: { type, crash } }: { opening: Opening }) {
  const [title, setTitle] = useState(() => (crash ? crashTitle(crash.report) : ""));
  const [text, setText] = useState("");
  const [build, setBuild] = useState(true);
  const [platform, setPlatform] = useState(true);
  const [log, setLog] = useState(true);
  const [withCrash, setWithCrash] = useState(crash !== undefined);
  const license = useLicense().data;
  const crashId = crash?.id ?? "";
  // Every part the switches may send, as the server would send it now; the title and the text are the form's.
  const preview = useQuery({
    queryKey: ["support-preview", type, crashId],
    queryFn: async () =>
      (
        await reportingClient.sendSupportMessage({
          type,
          includeBuild: true,
          includePlatform: true,
          includeLog: true,
          crashId,
          validateOnly: true,
        })
      ).item ?? null,
    staleTime: 0,
    gcTime: 0,
  });
  const keyed = preview.data ? preview.data.keyed : license?.license !== undefined;
  const send = useMutation({
    mutationFn: async () =>
      (
        await reportingClient.sendSupportMessage({
          type,
          title: title.trim(),
          text,
          includeBuild: build,
          includePlatform: platform,
          includeLog: log,
          crashId: withCrash ? crashId : "",
        })
      ).item,
    onSuccess: (item) => {
      closeSupport();
      void announce(item, withCrash ? crash : undefined);
    },
  });
  const ready = title.trim() !== "" && text.trim() !== "";
  const submit = () => {
    if (ready && !send.isPending) send.mutate();
  };
  return (
    <>
      <div className="dialog-body" data-busy={send.isPending}>
        <wa-input
          ref={crash ? undefined : autofocus}
          label="Title"
          required
          maxlength={TITLE_MAX}
          disabled={send.isPending}
          value={title}
          onInput={(e) => setTitle(typed(e))}
        ></wa-input>
        <wa-textarea
          ref={crash ? autofocus : undefined}
          label="Text"
          hint={HINTS[type]}
          required
          rows={6}
          maxlength={TEXT_MAX}
          disabled={send.isPending}
          value={text}
          onInput={(e) => setText(typed(e))}
          onKeyDown={onCtrlEnter(submit)}
        ></wa-textarea>
        <section className="support-parts" aria-label="Sent with it">
          <span className="eyebrow">Sent with it, each only while its switch is on</span>
          <Part
            label="App version"
            checked={build}
            onChange={setBuild}
            fold="Show the app version"
            preview={preview}
            shown={(m) => (
              <ReportJson label="The app version" text={messageJson(BuildSchema, m.build)} />
            )}
          />
          <Part
            label="Operating system"
            checked={platform}
            onChange={setPlatform}
            fold="Show the operating system"
            preview={preview}
            shown={(m) => (
              <ReportJson
                label="The operating system"
                text={messageJson(PlatformSchema, m.platform)}
              />
            )}
          />
          <Part
            label="Log"
            checked={log}
            onChange={setLog}
            fold="Show the log"
            preview={preview}
            shown={(m) => (
              <ReportJson
                label="The log"
                text={m.logLines.length > 0 ? m.logLines.join("\n") : "No lines yet."}
              />
            )}
          />
          {crash && (
            <Part
              label={`The crash report of ${when(crash.report?.crashTime)}`}
              checked={withCrash}
              onChange={setWithCrash}
              fold="Show the crash report"
              preview={preview}
              shown={(m) => (
                <ReportJson
                  label="The crash report"
                  text={messageJson(CrashReportSchema, m.crashReport)}
                />
              )}
            />
          )}
        </section>
        <p className="text-quiet form-note">
          dbSelect adds nothing else: no SQL, no value, none of a connection's details.{" "}
          {keyed ? (
            "Sent with your license key, so support can reply to its buyer."
          ) : (
            <>
              Sent with no name or email: support cannot reply. For an answer, use{" "}
              <a href={SUPPORT_URL} target="_blank" rel="noopener">
                dbselect.app/support
              </a>
              .
            </>
          )}
        </p>
        {send.error && <ErrorCallout title="It was not sent" error={send.error} onRetry={submit} />}
      </div>
      <wa-button slot="footer" appearance="plain" disabled={send.isPending} onClick={closeSupport}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        className="cta"
        disabled={!ready}
        loading={send.isPending}
        onClick={submit}
      >
        Send
      </wa-button>
    </>
  );
}

/** Part is a switch for one part of the message, with a fold that shows the part as it would go. */
function Part({
  label,
  checked,
  onChange,
  fold,
  preview,
  shown,
}: {
  label: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  fold: string;
  preview: UseQueryResult<OutboxItem | null>;
  shown: (message: SupportMessage) => ReactNode;
}) {
  const message =
    preview.data?.request.case === "support"
      ? preview.data.request.value.supportMessage
      : undefined;
  return (
    <div className="support-part">
      <wa-switch checked={checked} onInput={(e) => onChange((e.target as WaSwitch).checked)}>
        {label}
      </wa-switch>
      <wa-details
        className="support-preview"
        appearance="plain"
        onwa-show={own(() => void preview.refetch())}
      >
        <span slot="summary">{fold}</span>
        {preview.error ? (
          <ErrorCallout
            title="It cannot be shown"
            error={preview.error}
            onRetry={() => void preview.refetch()}
          />
        ) : message ? (
          shown(message)
        ) : (
          <Busy>Reading it…</Busy>
        )}
      </wa-details>
    </div>
  );
}

/**
 * announce says how Send's first try went, once it has: the message is already queued, so the form closed at
 * once. A crash told of is dismissed with it.
 */
async function announce(item: OutboxItem | undefined, crash: LocalCrash | undefined) {
  if (crash) await reportingClient.dismissCrash({ id: crash.id }).catch(() => undefined);
  const { message, variant } = sentNotice(item && (await settled(item.id)));
  notify(message, variant, variant === "success" ? 3000 : 6000);
  await refreshReporting();
}
