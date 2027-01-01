import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import { useMutation } from "@tanstack/react-query";
import { useState, useSyncExternalStore } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { fileName } from "~/files/model";
import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import { errorMessage } from "~/lib/api";
import { own } from "~/lib/events";
import { listenerSet } from "~/lib/listeners";
import { type Certificate, CertificateFields } from "./certificate-fields";

interface Asked {
  path: string;
  /** why is the refusal that asks, which names the certificate. */
  why: unknown;
  connect: (certificate: Certificate) => Promise<Connection>;
  settle: (connection: Connection | undefined) => void;
}

/** opened is what the certificate gave, which waits for the dialog to close: the next backup may ask in it. */
let state: { open: boolean; asked: Asked | null; opened?: Connection } = {
  open: false,
  asked: null,
};
const listeners = listenerSet();

function set(next: typeof state) {
  state = next;
  listeners.notify();
}

/**
 * askCertificate asks for the certificate of an encrypted backup until one opens it. It answers with the connection, or
 * with none where the customer has no certificate to give.
 */
export function askCertificate(
  path: string,
  why: unknown,
  connect: Asked["connect"],
): Promise<Connection | undefined> {
  state.asked?.settle(undefined);
  return new Promise((settle) => set({ open: true, asked: { path, why, connect, settle } }));
}

const none: Certificate = { certificate: "", privateKey: "", password: "" };

/**
 * NEEDS finds, in the refusal that asks, whether the key is the database's own and the certificate's thumbprint. It
 * asks, so it is said as a sentence: the red of a failure is for a certificate or a password that was tried.
 */
const NEEDS =
  /the (database in the )?backup is encrypted by the certificate whose thumbprint is (0x[0-9A-Fa-f]+)/;

/** CertificateDialog is where askCertificate asks. */
export function CertificateDialog() {
  const { open, asked } = useSyncExternalStore(
    listeners.subscribe,
    () => state,
    () => state,
  );
  const [given, setGiven] = useState(none);
  const { mutate, isPending, error, reset } = useMutation({
    mutationFn: (a: Asked) =>
      a.connect({
        ...given,
        certificate: given.certificate.trim(),
        privateKey: given.privateKey.trim(),
      }),
    onSuccess: (opened) => {
      set({ ...state, open: false, opened });
    },
  });
  const ready = given.certificate.trim() !== "" && given.privateKey.trim() !== "" && !isPending;
  const needs = asked && NEEDS.exec(errorMessage(asked.why));
  const submit = () => {
    if (asked && ready) {
      mutate(asked);
    }
  };
  return (
    <wa-dialog
      label="This backup is encrypted"
      open={open}
      onwa-hide={own((event) => {
        if (isPending && open) event.preventDefault();
      })}
      onwa-after-hide={own(() => {
        const { opened } = state;
        set({ open: false, asked: null });
        asked?.settle(opened);
        setGiven(none);
        reset();
      })}
      style={{ "--width": "36rem" }}
    >
      {asked && (
        <form
          className="wa-stack wa-gap-m"
          onSubmit={(event) => {
            event.preventDefault();
            submit();
          }}
        >
          {needs ? (
            <p className="stage-note">
              {needs[1] && "The database in "}
              <span className="mono">{fileName(asked.path)}</span> is encrypted by the certificate
              whose thumbprint is{" "}
              <span className="mono" style={{ overflowWrap: "anywhere" }}>
                {needs[2]}
              </span>
              . It opens with that certificate and its private key, which stay on this machine.
            </p>
          ) : (
            <p className="stage-note">
              <span className="mono">{fileName(asked.path)}</span> opens with the certificate it was
              encrypted by, which stays on this machine. {errorMessage(asked.why)}
            </p>
          )}
          <CertificateFields value={given} onChange={(patch) => setGiven({ ...given, ...patch })} />
          {error && <ErrorCallout title="The backup was not opened" error={error} />}
          <button type="submit" hidden />
        </form>
      )}
      <wa-button
        slot="footer"
        appearance="plain"
        disabled={isPending}
        onClick={() => set({ ...state, open: false })}
      >
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        className="cta"
        disabled={!ready && !isPending}
        loading={isPending}
        onClick={submit}
      >
        Open
      </wa-button>
    </wa-dialog>
  );
}
