import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faBan } from "@fortawesome/sharp-solid-svg-icons/faBan";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useLocation } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { StepLabel, useLicenseAsked, useLicenseSettled } from "~/components/license";
import { autofocus } from "~/lib/autofocus";
import { own } from "~/lib/events";
import {
  chooseReporting,
  CRASH_HINT,
  PRIVACY_URL,
  type ReportingChoice,
  reportingQuery,
  unanswered,
  UPDATE_HINT,
  USAGE_HINT,
} from "~/lib/reporting";
import { SettingRow } from "~/settings/row";

const TITLE = "Crash reports, usage, and updates";

/**
 * ReportingDialog asks about crash reports, usage analytics, and the update check, once a page load while
 * unanswered, after the License dialog is done and never over the docs. Only Continue saves; closed any other
 * way, it asks again on the next load, and nothing is counted, sent, or downloaded until then.
 */
export function ReportingDialog() {
  const { data } = useQuery(reportingQuery);
  const settled = useLicenseSettled();
  const second = useLicenseAsked();
  const { pathname } = useLocation();
  const [asked, setAsked] = useState(false);
  const [open, setOpen] = useState(false);
  const asks = unanswered(data?.reporting);
  useEffect(() => {
    if (asks && settled && !asked && !pathname.startsWith("/docs")) {
      setAsked(true);
      setOpen(true);
    }
  }, [asks, settled, asked, pathname]);
  // The dialog is drawn shut before it is asked for: one drawn already open shows without its events or its motion.
  return (
    <wa-dialog
      label={TITLE}
      className="welcome-dialog"
      open={open}
      onwa-after-hide={own(() => setOpen(false))}
    >
      {asked && second && <StepLabel step={2} title={TITLE} />}
      {asked && <ReportingForm onDone={() => setOpen(false)} />}
    </wa-dialog>
  );
}

/** ALL_OFF is where the screen starts: a switch is on only once the customer turns it on, which is what makes it consent. */
const ALL_OFF: ReportingChoice = { crashReports: false, usageAnalytics: false, updateCheck: false };

function ReportingForm({ onDone }: { onDone: () => void }) {
  const [choice, setChoice] = useState(ALL_OFF);
  const save = useMutation({
    mutationFn: () => chooseReporting(choice),
    onSuccess: onDone,
  });
  return (
    <>
      <div className="dialog-body">
        <p>
          <strong>We recommend turning all three on.</strong> Nothing is sent or downloaded until
          you press Continue.
        </p>
        <ReportingSwitches focused choice={choice} disabled={save.isPending} onChange={setChoice} />
        <NeverSent />
        <WhatIsSent />
        <p className="text-quiet form-note">
          <a href={PRIVACY_URL} target="_blank" rel="noopener">
            Privacy policy
          </a>
          . Change these in Settings, Privacy.
        </p>
        {save.error && (
          <ErrorCallout
            title="The choice was not saved"
            error={save.error}
            onRetry={() => save.mutate()}
          />
        )}
      </div>
      <wa-button
        slot="footer"
        variant="brand"
        className="cta"
        loading={save.isPending}
        onClick={() => !save.isPending && save.mutate()}
      >
        Continue
      </wa-button>
    </>
  );
}

const SWITCHES: { field: keyof ReportingChoice; name: string; hint: string }[] = [
  { field: "crashReports", name: "Crash reports", hint: CRASH_HINT },
  { field: "usageAnalytics", name: "Usage analytics", hint: USAGE_HINT },
  { field: "updateCheck", name: "Check for updates", hint: UPDATE_HINT },
];

/** ReportingSwitches are the three switches, on the reporting screen and on Settings, Privacy. */
export function ReportingSwitches({
  choice,
  disabled,
  flash,
  focused,
  onChange,
}: {
  choice: ReportingChoice;
  disabled?: boolean;
  /** focused puts the keyboard on the first switch when the dialog that holds them opens. */
  focused?: boolean;
  /** flash changes each time a choice is saved, and marks the switches for a moment. */
  flash?: number;
  onChange: (choice: ReportingChoice) => void;
}) {
  return (
    <div className="setting-list">
      {SWITCHES.map(({ field, name, hint }, i) => (
        <SettingRow key={field} control="switch" name={name} hint={hint} flash={flash}>
          <wa-switch
            ref={focused && i === 0 ? autofocus : undefined}
            checked={choice[field]}
            disabled={disabled}
            onInput={(e) => onChange({ ...choice, [field]: (e.target as WaSwitch).checked })}
          >
            <span className="wa-visually-hidden">{name}</span>
          </wa-switch>
        </SettingRow>
      ))}
    </div>
  );
}

export function NeverSent() {
  return (
    <p className="never-sent">
      <FontAwesomeIcon icon={faBan} />
      <span>
        <strong>Never sent:</strong> SQL, values, a connection's details, hosts, schemas, or table
        names.
      </span>
    </p>
  );
}

/** WhatIsSent folds the list of every field each report carries, and the update check's one request. */
export function WhatIsSent() {
  return (
    <wa-details className="what-is-sent">
      <span slot="summary">Exactly what is sent</span>
      <div className="what-is-sent-body">
        <p>
          <strong>A crash report</strong>, when dbSelect crashes or one of its calls fails with an
          internal error: the report's ID, made from the time and a random number; the kind of
          crash; dbSelect's version, and the day it was released; the operating system, its version,
          and the processor's architecture; when it crashed, and how long dbSelect had run; the Go
          runtime's own message, with any other panic's value withheld; the call that failed; the
          exit code or the signal that ended dbSelect, when it stopped with no crash output; the
          stack, without its arguments' values; and the log's last 100 lines: each line's time,
          level, and message, with only the names and counts dbSelect writes itself.
        </p>
        <p>
          <strong>Usage counts</strong>, once a day for the day before, in UTC: a random install ID,
          made when usage analytics are turned on and replaced by Reset ID; dbSelect's version, and
          the day it was released; the operating system, its version, and the processor's
          architecture; the kind of license; the kinds of database you opened, such as PostgreSQL;
          and how many times dbSelect started, a connection opened, an SSH tunnel was used, a query
          ran, a table opened, changes were committed, a file was imported, a table's structure
          changed, an ER diagram opened, a chart was drawn, a chart was saved, a dashboard opened, a
          query was saved, a result was exported, and an AI client called a tool.
        </p>
        <p>
          Neither carries your license key, your name, or your email. Both go to dbselect.app alone,
          and wait on this machine while it cannot be reached.
        </p>
        <p>
          <strong>The update check</strong>, once a day: one request for{" "}
          <span className="mono">https://dbselect.app/api/releases</span>, which names only dbSelect
          and carries no cookie, install ID, license key, or version. What comes back is the list of
          versions, signed by dbselect.app, which dbSelect checks and keeps beside the config file.
        </p>
      </div>
    </wa-details>
  );
}

/** ReportJson shows what is sent, as it is sent. */
export function ReportJson({ label, text }: { label: string; text: string }) {
  return (
    <pre className="report-json" aria-label={label} tabIndex={0}>
      {text}
    </pre>
  );
}
