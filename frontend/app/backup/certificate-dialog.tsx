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

let state: { open: boolean; asked: Asked | null } = { open: false, asked: null };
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
    onSuccess: (connection, a) => {
      a.settle(connection);
      set({ ...state, open: false });
    },
  });
  const ready = given.certificate.trim() !== "" && given.privateKey.trim() !== "" && !isPending;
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
        asked?.settle(undefined);
        set({ open: false, asked: null });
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
          <p className="stage-note">
            <span className="mono">{fileName(asked.path)}</span> opens with the certificate it was
            encrypted by, which stays on this machine.
          </p>
          <CertificateFields value={given} onChange={(patch) => setGiven({ ...given, ...patch })} />
          <ErrorCallout
            title={error ? "The backup was not opened" : "The certificate it needs"}
            error={error ?? new Error(errorMessage(asked.why))}
          />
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
