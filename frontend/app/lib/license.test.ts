import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { Kind, LicenseSchema } from "~/gen/dbselect/license/v1/license_pb";
import { LicenseState, LicenseStatusSchema } from "~/gen/dbselect/v1/license_service_pb";
import { asksForLicense, badgeText, licenseSummary } from "./license";

const at = (iso: string) => timestampFromDate(new Date(iso));

describe("badgeText", () => {
  const key = create(LicenseSchema, {
    kind: Kind.ORGANIZATION,
    licensee: "Acme Inc",
    seats: 10,
    updateEndTime: at("2027-11-19T00:00:00Z"),
  });
  it.each([
    [{ state: LicenseState.UNCHOSEN }, "Choose a license"],
    [{ state: LicenseState.NONCOMMERCIAL }, "Noncommercial"],
    [
      {
        state: LicenseState.FREE_TRIAL,
        trialStartTime: at("2026-11-19T00:00:00Z"),
        trialEndTime: at("2026-12-20T00:00:00Z"),
      },
      "Free Trial until Dec 19",
    ],
    [{ state: LicenseState.FREE_TRIAL_ENDED }, "Free Trial ended"],
    [{ state: LicenseState.UPDATES_ENDED, license: key }, "Updates ended Nov 19, 2027"],
    [{ state: LicenseState.REVOKED }, "License key revoked"],
    [{ state: LicenseState.KEY, license: key }, undefined],
  ])("shows %o as %s", (status, want) => {
    expect(badgeText(create(LicenseStatusSchema, status))).toBe(want);
  });
});

describe("asksForLicense", () => {
  it.each([
    [LicenseState.UNCHOSEN, true],
    [LicenseState.FREE_TRIAL_ENDED, true],
    [LicenseState.REVOKED, true],
    [LicenseState.NONCOMMERCIAL, false],
    [LicenseState.FREE_TRIAL, false],
    [LicenseState.KEY, false],
    [LicenseState.UPDATES_ENDED, false],
  ])("state %i asks: %s", (state, want) => {
    expect(asksForLicense(create(LicenseStatusSchema, { state }))).toBe(want);
  });
});

describe("licenseSummary", () => {
  it("counts an organization license's floating seats", () => {
    const license = create(LicenseSchema, {
      kind: Kind.ORGANIZATION,
      licensee: "Acme Inc",
      seats: 10,
    });
    expect(licenseSummary(license)).toBe("Organization license · 10 floating seats");
  });

  it("gives an individual license no seats", () => {
    const license = create(LicenseSchema, { kind: Kind.INDIVIDUAL, licensee: "Ada", seats: 1 });
    expect(licenseSummary(license)).toBe("Individual license");
  });
});
