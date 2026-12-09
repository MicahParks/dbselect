import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import { faCertificate } from "@fortawesome/sharp-solid-svg-icons/faCertificate";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useSyncExternalStore } from "react";
import { useLocation } from "react-router";

import { ChoiceForm, KeyForm } from "~/components/license-forms";
import { type Command, useCommands } from "~/components/palette";
import { LicenseState, type LicenseStatus } from "~/gen/dbselect/v1/license_service_pb";
import { own } from "~/lib/events";
import {
  asksForLicense,
  badgeText,
  day,
  trialLastDay,
  useLicense,
  useLicenseRefresh,
} from "~/lib/license";
import { listenerSet } from "~/lib/listeners";
import { reportingQuery, unanswered } from "~/lib/reporting";

// The one License dialog is the root's; the badge and the connect screen's line open it from anywhere.
let dialogOpen = false;
/** opens counts the dialog's openings, so each starts its form afresh. */
let opens = 0;
/** asked is whether the dialog has opened by itself this page load, which it does once. */
let asked = false;
/** unbidden is whether the opening on screen is the dialog's own, not the badge's or the line's. */
let unbidden = false;
/** leaving is whether the dialog has begun to close: it is still drawn, and no longer in the way. */
let leaving = false;
const listeners = listenerSet();

function setDialogOpen(open: boolean) {
  if (open && !dialogOpen) opens += 1;
  dialogOpen = open;
  leaving = false;
  listeners.notify();
}

function setLeaving() {
  leaving = true;
  listeners.notify();
}

export function openLicenseDialog() {
  unbidden = false;
  setDialogOpen(true);
}

/**
 * useLicenseSettled is whether the License dialog is done with this page load: its license read, the dialog
 * closed or closing, and not about to open by itself. The reporting screen waits for it, and so fades in as the
 * License dialog fades out, with no bare screen between the two.
 */
export function useLicenseSettled(): boolean {
  const { data, isPending } = useLicense();
  const open = useSyncExternalStore(listeners.subscribe, () => dialogOpen && !leaving);
  const done = useSyncExternalStore(listeners.subscribe, () => asked);
  return !isPending && !open && (!asksForLicense(data) || done);
}

/**
 * useLicenseAsked is whether the License dialog opened by itself on this page load: the reporting screen that
 * follows it is then the second of two steps.
 */
export function useLicenseAsked(): boolean {
  return useSyncExternalStore(listeners.subscribe, () => asked);
}

/**
 * StepLabel is a dialog's title under which of the first start's two steps it is: the License dialog and the
 * reporting screen are numbered only on a load that asks both.
 */
export function StepLabel({ step, title }: { step: 1 | 2; title: string }) {
  return (
    <span slot="label" className="dialog-step">
      <span className="eyebrow dialog-step-count" data-step={step}>
        Step {step} of 2
      </span>
      <span>{title}</span>
    </span>
  );
}

/** LicenseBadge is the reminder at the top of a screen: every license shows it but a key that covers this version. */
export function LicenseBadge() {
  const { data } = useLicense();
  const text = badgeText(data);
  if (!text) return null;
  return (
    <button type="button" className="license-badge" onClick={openLicenseDialog}>
      {text}
    </button>
  );
}

/** LicenseLine states the license at the foot of the connect screen and opens the dialog. */
export function LicenseLine() {
  const { data } = useLicense();
  if (!data) return null;
  return (
    <div className="license-line">
      <span className="text-quiet">{lineText(data)}</span>
      <wa-button size="s" appearance="plain" onClick={openLicenseDialog}>
        License
      </wa-button>
    </div>
  );
}

function lineText(status: LicenseStatus): string {
  switch (status.state) {
    case LicenseState.KEY:
    case LicenseState.UPDATES_ENDED:
      return `Licensed to ${status.license?.licensee ?? ""}`;
    case LicenseState.NONCOMMERCIAL:
      return "Noncommercial license";
    case LicenseState.FREE_TRIAL:
      return `Free Trial until ${day(trialLastDay(status))}`;
    case LicenseState.FREE_TRIAL_ENDED:
      return "The Free Trial has ended";
    case LicenseState.REVOKED:
      return "The license key was revoked";
  }
  return "No license chosen";
}

/**
 * LicenseDialog is the License dialog, mounted at the root. While the app asks for a license it opens by itself
 * once a page load, never over the docs; closed, the badge stays. On a load that also asks about reporting, it
 * is the first of two steps.
 */
export function LicenseDialog() {
  const { data } = useLicense();
  useLicenseRefresh(data);
  const reporting = useQuery(reportingQuery).data?.reporting;
  const open = useSyncExternalStore(listeners.subscribe, () => dialogOpen);
  const opening = useSyncExternalStore(listeners.subscribe, () => opens);
  const itself = useSyncExternalStore(listeners.subscribe, () => unbidden);
  const { pathname } = useLocation();
  const asks = asksForLicense(data);
  useEffect(() => {
    if (asks && !asked && !pathname.startsWith("/docs")) {
      asked = true;
      unbidden = true;
      setDialogOpen(true);
    }
  }, [asks, pathname]);
  useCommands((): Command[] =>
    data
      ? [
          {
            id: "app:license",
            group: "dbSelect",
            label: "License",
            detail: lineText(data),
            icon: faCertificate,
            keywords: "license key activate noncommercial free trial buy terms",
            run: openLicenseDialog,
          },
        ]
      : [],
  );
  if (!data) return null;
  const title = asks ? "Choose your license" : "License";
  const close = () => setDialogOpen(false);
  return (
    <wa-dialog
      label={title}
      className="welcome-dialog"
      open={open}
      light-dismiss
      onwa-hide={own(setLeaving)}
      onwa-after-hide={own(close)}
    >
      {itself && unanswered(reporting) && <StepLabel step={1} title={title} />}
      {data.license ? (
        <KeyForm key={opening} status={data} onDone={close} />
      ) : (
        <ChoiceForm key={opening} status={data} onDone={close} />
      )}
    </wa-dialog>
  );
}
