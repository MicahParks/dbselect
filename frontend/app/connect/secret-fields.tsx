import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";

import { PasswordStore } from "~/gen/dbselect/v1/connection_pb";
import { typed } from "~/lib/events";

/** Secret is a secret as the form holds it: typed, where a saved connection keeps it, and the command that prints it. */
interface Secret {
  value: string;
  store: PasswordStore;
  /** command is the command store's, as one line. */
  command: string;
}

/**
 * SecretFields are a secret kept as a connection's password is: typed unless a command prints it, where it is kept,
 * and the command. Each label names the secret, so no two fields of the form share one.
 */
export function SecretFields({
  labels,
  hint,
  placeholder,
  secret,
  keyring,
  set,
}: {
  labels: { value: string; store: string; command: string };
  hint?: string;
  /** placeholder is the command's. */
  placeholder: string;
  secret: Secret;
  keyring: boolean;
  /** set takes the secret whole, one of its parts changed. */
  set: (secret: Secret) => void;
}) {
  const command = secret.store === PasswordStore.COMMAND;
  return (
    <>
      {!command && (
        <wa-input
          label={labels.value}
          type="password"
          password-toggle
          autocomplete="off"
          value={secret.value}
          style={{ gridColumn: "span 3" }}
          onInput={(e) => set({ ...secret, value: typed(e) })}
        >
          {hint && <span slot="hint">{hint}</span>}
        </wa-input>
      )}
      <wa-select
        label={labels.store}
        value={String(secret.store)}
        style={{ gridColumn: "span 3" }}
        onInput={(e) =>
          set({ ...secret, store: Number((e.target as WaSelect).value) as PasswordStore })
        }
      >
        <StoreOptions keyring={keyring} />
      </wa-select>
      {command && (
        <wa-input
          label={labels.command}
          placeholder={placeholder}
          value={secret.command}
          className="mono-value"
          autocomplete="off"
          spellcheck={false}
          style={{ gridColumn: "span 3" }}
          onInput={(e) => set({ ...secret, command: typed(e) })}
        >
          <span slot="hint">Run as the connection's own command is: no shell, the first line.</span>
        </wa-input>
      )}
    </>
  );
}

/** StoreOptions are where a secret may be kept: the keyring, where the machine has one, the config file, or a command. */
export function StoreOptions({ keyring }: { keyring: boolean }) {
  return (
    <>
      <wa-option value={String(PasswordStore.KEYRING)} disabled={!keyring}>
        System keyring
      </wa-option>
      <wa-option value={String(PasswordStore.UNSPECIFIED)}>Config file</wa-option>
      <wa-option value={String(PasswordStore.COMMAND)}>A command</wa-option>
    </>
  );
}
