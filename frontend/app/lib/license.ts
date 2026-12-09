import { timestampDate } from "@bufbuild/protobuf/wkt";
import { queryOptions, useQuery } from "@tanstack/react-query";
import { useEffect } from "react";

import { Kind, type License } from "~/gen/dbselect/license/v1/license_pb";
import {
  type FreeLicense,
  LicenseState,
  type LicenseStatus,
} from "~/gen/dbselect/v1/license_service_pb";
import { licenseClient, queryClient } from "./api";

/** BUY_URL is where a license key is bought, handed to the browser as the support form's address is. */
export const BUY_URL = "https://dbselect.app/buy";

const DAY_MS = 86_400_000;
/** A timer is set no further ahead than this, since setTimeout overflows past about 24 days. */
const MAX_WAIT_MS = DAY_MS;

// The license changes only through ActivateLicense and ChooseFreeLicense, which write the cache, and when the
// Free Trial's days run out, which useLicenseRefresh watches for.
const licenseQuery = queryOptions({
  queryKey: ["license"],
  queryFn: async (): Promise<LicenseStatus | undefined> =>
    (await licenseClient.getLicense({})).status,
  staleTime: Infinity,
});

export function useLicense() {
  return useQuery(licenseQuery);
}

export function refetchLicense() {
  return queryClient.fetchQuery({ ...licenseQuery, staleTime: 0 });
}

export async function activateLicense(key: string): Promise<LicenseStatus | undefined> {
  const { status } = await licenseClient.activateLicense({ key });
  queryClient.setQueryData(licenseQuery.queryKey, status);
  return status;
}

export async function chooseFreeLicense(license: FreeLicense): Promise<void> {
  const { status } = await licenseClient.chooseFreeLicense({ license });
  queryClient.setQueryData(licenseQuery.queryKey, status);
}

/** useLicenseRefresh asks again when the Free Trial's last day is over, so a page left open sees it end. */
export function useLicenseRefresh(status: LicenseStatus | undefined) {
  const end =
    status?.state === LicenseState.FREE_TRIAL && status.trialEndTime
      ? timestampDate(status.trialEndTime).getTime()
      : undefined;
  useEffect(() => {
    if (end === undefined) return;
    const timer = setTimeout(
      () => void queryClient.invalidateQueries({ queryKey: licenseQuery.queryKey }),
      Math.min(Math.max(end - Date.now(), 0), MAX_WAIT_MS),
    );
    return () => clearTimeout(timer);
  }, [end]);
}

/** asksForLicense is a state the app opens the License dialog in by itself, on each load. */
export function asksForLicense(status: LicenseStatus | undefined): boolean {
  return (
    status?.state === LicenseState.UNCHOSEN ||
    status?.state === LicenseState.FREE_TRIAL_ENDED ||
    status?.state === LicenseState.REVOKED
  );
}

/** thisBuild is the version of dbSelect running and the day it was released, each as far as the build carries it. */
export function thisBuild(status: LicenseStatus | undefined): string {
  const released = status?.releaseTime && day(timestampDate(status.releaseTime));
  if (status?.version && released) return `${status.version}, released ${released}`;
  return status?.version || (released ? `Released ${released}` : "");
}

/** day formats a time the server sends at 00:00 UTC as that day: the server counts days in UTC. */
export function day(date: Date | undefined, year = true): string {
  if (!date) return "";
  return date.toLocaleDateString(undefined, {
    timeZone: "UTC",
    month: "short",
    day: "numeric",
    ...(year && { year: "numeric" }),
  });
}

/** trialLastDay is the Free Trial's last day: the day before its end. */
export function trialLastDay(status: LicenseStatus): Date | undefined {
  return status.trialEndTime && new Date(timestampDate(status.trialEndTime).getTime() - DAY_MS);
}

/** updateEnd is the day a license key's updates end. */
export function updateEnd(license: License | undefined): Date | undefined {
  return license?.updateEndTime && timestampDate(license.updateEndTime);
}

/** badgeText is the badge's words, or undefined for a license key that covers this version. */
export function badgeText(status: LicenseStatus | undefined): string | undefined {
  switch (status?.state) {
    case LicenseState.UNCHOSEN:
      return "Choose a license";
    case LicenseState.NONCOMMERCIAL:
      return "Noncommercial";
    case LicenseState.FREE_TRIAL:
      return `Free Trial until ${day(trialLastDay(status), false)}`;
    case LicenseState.FREE_TRIAL_ENDED:
      return "Free Trial ended";
    case LicenseState.UPDATES_ENDED:
      return `Updates ended ${day(updateEnd(status.license))}`;
    case LicenseState.REVOKED:
      return "License key revoked";
  }
  return undefined;
}

export function licenseSummary(license: License): string {
  return license.kind === Kind.ORGANIZATION
    ? `Organization license · ${license.seats} floating seats`
    : "Individual license";
}
