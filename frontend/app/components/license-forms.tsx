import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import "@awesome.me/webawesome-pro/dist/components/radio/radio.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import type WaRadioGroup from "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { faArrowUpRightFromSquare } from "@fortawesome/sharp-solid-svg-icons/faArrowUpRightFromSquare";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { type LicenseName, LicenseText } from "~/components/license-text";
import { notify } from "~/components/toast";
import {
  FreeLicense,
  LicenseState,
  type LicenseStatus,
} from "~/gen/dbselect/v1/license_service_pb";
import { onCtrlEnter, typed } from "~/lib/events";
import {
  activateLicense,
  BUY_URL,
  chooseFreeLicense,
  day,
  licenseSummary,
  thisBuild,
  trialLastDay,
  updateEnd,
} from "~/lib/license";

type Choice = "noncommercial" | "free-trial" | "key";

function current(status: LicenseStatus): Choice | undefined {
  switch (status.state) {
    case LicenseState.NONCOMMERCIAL:
      return "noncommercial";
    case LicenseState.FREE_TRIAL:
      return "free-trial";
  }
  return undefined;
}

const TEXT_OF: Record<Choice, LicenseName> = {
  noncommercial: "noncommercial",
  "free-trial": "free-trial",
  key: "commercial",
};

function choiceIntro(status: LicenseStatus, trialLastDay: string): string {
  switch (status.state) {
    case LicenseState.FREE_TRIAL_ENDED:
      return `Your Free Trial ended after ${trialLastDay}. Choose another license to keep using dbSelect.`;
    case LicenseState.REVOKED:
      return "Your license key was revoked. Enter another key, or choose a free license if one covers you.";
  }
  return "Choose the license you use dbSelect under. It is saved in the config file, and you can change it here.";
}

/** ChoiceForm picks a free license or takes a license key, while no key is held. */
export function ChoiceForm({ status, onDone }: { status: LicenseStatus; onDone: () => void }) {
  const [choice, setChoice] = useState<Choice | undefined>(() => current(status));
  const [key, setKey] = useState("");
  const trialEnd = status.trialEndTime && timestampDate(status.trialEndTime).getTime();
  const trialOver = trialEnd !== undefined && trialEnd <= Date.now();
  const lastDay = day(trialLastDay(status));
  const save = useMutation({
    mutationFn: async () => {
      if (choice === "key") return (await activateLicense(key))?.license?.licensee;
      await chooseFreeLicense(
        choice === "free-trial" ? FreeLicense.FREE_TRIAL : FreeLicense.NONCOMMERCIAL,
      );
    },
    onSuccess: (licensee) => {
      onDone();
      notify(licensee ? `Licensed to ${licensee}` : "License saved");
    },
  });
  const ready =
    choice === "key" ? key.trim() !== "" : choice !== undefined && choice !== current(status);
  const submit = () => {
    if (ready && !save.isPending) save.mutate();
  };
  return (
    <>
      <div className="dialog-body">
        <p>{choiceIntro(status, lastDay)}</p>
        <wa-radio-group
          label="License"
          className="license-choices label-hidden"
          value={choice ?? ""}
          disabled={save.isPending}
          onInput={(e) => {
            setChoice((e.target as WaRadioGroup).value as Choice);
            save.reset();
          }}
        >
          <wa-radio value="noncommercial" className="license-card">
            <span className="license-card-text">
              <span className="license-card-name">
                <strong>Noncommercial</strong>
                <span className="eyebrow">free</span>
              </span>
              <span className="license-card-for">
                Personal use with no commercial purpose, and charities, schools, public research,
                public safety and health, environmental, and government organizations of any size.
              </span>
            </span>
          </wa-radio>
          <wa-radio value="free-trial" className="license-card" disabled={trialOver}>
            <span className="license-card-text">
              <span className="license-card-name">
                <strong>Free Trial</strong>
                <span className="eyebrow">{trialOver ? "ended" : "free for 31 days"}</span>
              </span>
              <span className="license-card-for">
                {trialOver
                  ? `Ended after ${lastDay}: it runs once.`
                  : status.trialStartTime
                    ? `Evaluating dbSelect, until ${lastDay}.`
                    : "Evaluating dbSelect, for 31 days from today. It runs once."}
              </span>
            </span>
          </wa-radio>
          <wa-radio value="key" className="license-card">
            <span className="license-card-text">
              <span className="license-card-name">
                <strong>License key</strong>
                <span className="eyebrow">paid</span>
              </span>
              <span className="license-card-for">
                Any other use, such as work at a business of any size, freelancing included.
              </span>
            </span>
          </wa-radio>
        </wa-radio-group>
        {choice === "key" && (
          <div className="enter license-entry">
            <KeyField label="License key" value={key} onChange={setKey} onSubmit={submit} />
            <div className="form-actions">
              <wa-button appearance="outlined" href={BUY_URL} target="_blank" rel="noopener">
                Buy a license key
                <span slot="end">
                  <FontAwesomeIcon icon={faArrowUpRightFromSquare} />
                </span>
              </wa-button>
            </div>
          </div>
        )}
        {save.error && (
          <ErrorCallout
            title={choice === "key" ? "The license was not activated" : "The license was not saved"}
            error={save.error}
          />
        )}
        <Terms licenses={choice ? [TEXT_OF[choice], "builds"] : ["builds"]} />
      </div>
      <wa-button slot="footer" appearance="plain" disabled={save.isPending} onClick={onDone}>
        Close
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        className="cta"
        loading={save.isPending}
        disabled={!ready}
        onClick={submit}
      >
        {choice === "key" ? "Activate" : "Save"}
      </wa-button>
    </>
  );
}

/** KeyForm shows the license a key grants and takes another key in its place. */
export function KeyForm({ status, onDone }: { status: LicenseStatus; onDone: () => void }) {
  const [key, setKey] = useState("");
  const activate = useMutation({
    mutationFn: () => activateLicense(key),
    onSuccess: (activated) => {
      onDone();
      notify(`Licensed to ${activated?.license?.licensee ?? "you"}`);
    },
  });
  const license = status.license!;
  const ended = status.state === LicenseState.UPDATES_ENDED;
  const end = day(updateEnd(license));
  const submit = () => {
    if (key.trim() !== "" && !activate.isPending) activate.mutate();
  };
  return (
    <>
      <div className="dialog-body">
        <div className="license-held">
          <span className="eyebrow">Licensed to</span>
          <strong className="license-holder">{license.licensee}</strong>
          <dl className="facts">
            <dt>License</dt>
            <dd>{licenseSummary(license)}</dd>
            <dt>Updates</dt>
            <dd>{ended ? `Ended ${end}` : `Until ${end}`}</dd>
            {thisBuild(status) && (
              <>
                <dt>This version</dt>
                <dd>{thisBuild(status)}</dd>
              </>
            )}
          </dl>
        </div>
        {ended && (
          <wa-callout variant="warning">
            <span slot="icon">
              <FontAwesomeIcon icon={faTriangleExclamation} />
            </span>
            This version of dbSelect was released after this key's updates ended. Renew with a new
            license key from dbselect.app, or run a version released before {end}. dbSelect keeps
            working either way.
          </wa-callout>
        )}
        <KeyField
          label="Replace it with another key"
          value={key}
          onChange={(next) => {
            setKey(next);
            activate.reset();
          }}
          onSubmit={submit}
        />
        {activate.error && (
          <ErrorCallout title="The license was not activated" error={activate.error} />
        )}
        <Terms licenses={["commercial", "builds"]} />
      </div>
      <wa-button slot="footer" appearance="plain" disabled={activate.isPending} onClick={onDone}>
        Close
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        loading={activate.isPending}
        disabled={key.trim() === ""}
        onClick={submit}
      >
        Activate
      </wa-button>
    </>
  );
}

/** Terms are the full texts the dialog's license comes under, each folded under its name. */
function Terms({ licenses }: { licenses: LicenseName[] }) {
  return (
    <section className="license-terms" aria-label="The terms">
      <span className="eyebrow">The terms</span>
      {licenses.map((license) => (
        <LicenseText key={license} license={license} />
      ))}
    </section>
  );
}

function KeyField({
  label,
  value,
  onChange,
  onSubmit,
}: {
  label: string;
  value: string;
  onChange: (key: string) => void;
  /** onSubmit is Ctrl+Enter in the field: a key is pasted, then sent. */
  onSubmit: () => void;
}) {
  return (
    <wa-textarea
      label={label}
      className="license-key"
      rows={3}
      resize="none"
      placeholder="DBSELECT-1.…"
      autocomplete="off"
      spellcheck={false}
      value={value}
      onInput={(e) => onChange(typed(e))}
      onKeyDown={onCtrlEnter(onSubmit)}
    ></wa-textarea>
  );
}
