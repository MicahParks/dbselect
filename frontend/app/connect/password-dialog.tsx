import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useRef, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { PasswordStore, type SavedConnection } from "~/gen/dbselect/v1/connection_pb";
import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import { client, configClient } from "~/lib/api";
import { useFocusOnMount } from "~/lib/autofocus";
import { own, typed } from "~/lib/events";
import { fetchEngines } from "~/lib/session";
import { fetchSettings } from "~/lib/settings";
import type { Draft } from "./draft";
import { draftOf, savedOf } from "./entry";
import { toolName, userOf, withLogin } from "./tools";

/** Login is what the dialog asks for. */
interface Login {
  username: string;
  password: string;
  tunnel: string;
  store: PasswordStore;
}

/** loginOf is a connection's draft with what was typed in it, none of it where the customer connects without. */
function loginOf(draft: Draft, login: Login, without: boolean): Draft {
  const password = without ? "" : login.password;
  const tunnel = without ? "" : login.tunnel;
  const store = without ? PasswordStore.UNSPECIFIED : login.store;
  return {
    ...draft,
    username: login.username.trim(),
    password,
    passwordStore: store,
    ...(draft.source === "url" && { url: withLogin(draft.url, login.username.trim(), password) }),
    ...(draft.sshSignIn === "password" && { sshPassword: tunnel, sshPasswordStore: store }),
    ...(draft.sshSignIn === "key" && { sshPassphrase: tunnel, sshPassphraseStore: store }),
  };
}

/**
 * PasswordDialog asks for what an import did not bring, the first time an imported connection is opened: its password,
 * its username where the tool's file named none, and its tunnel's. It saves them with the connection and connects.
 */
export function PasswordDialog({
  connection: c,
  readOnly,
  onOpened,
  onClose,
}: {
  connection: SavedConnection;
  readOnly: boolean;
  onOpened: (connection: Connection | undefined) => void;
  /** onClose is told whether the connection was saved, which its card then shows. */
  onClose: (saved: boolean) => void;
}) {
  const [open, setOpen] = useState(true);
  const load = useQuery({
    queryKey: ["imported-connection", c.name],
    gcTime: 0,
    staleTime: Number.POSITIVE_INFINITY,
    queryFn: async () => {
      const [{ connection }, { engines }, settings] = await Promise.all([
        configClient.getSavedConnection({ name: c.name }),
        fetchEngines(),
        fetchSettings(),
      ]);
      const draft = draftOf(connection ?? c, engines);
      return { draft, engines, keyring: settings.keyringAvailable };
    },
  });
  const saved = useRef(false);
  const attempt = useRef<AbortController | null>(null);
  const run = useMutation({
    mutationFn: async ({ login, without }: { login: Login; without: boolean }) => {
      if (!load.data) {
        return undefined;
      }
      const { draft, engines } = load.data;
      attempt.current = new AbortController();
      const { signal } = attempt.current;
      await configClient.updateSavedConnection(
        { name: c.name, connection: savedOf(loginOf(draft, login, without), engines) },
        { signal },
      );
      saved.current = true;
      const source = { case: "savedName", value: c.name } as const;
      return (await client.connect({ source, readOnly }, { signal })).connection;
    },
    onSuccess: onOpened,
  });
  const busy = run.isPending;
  return (
    <wa-dialog
      label={`Password for ${c.name}`}
      className="password-dialog"
      open={open}
      light-dismiss
      onwa-hide={own((event) => {
        // The dialog asks before every close, its caller's too: `open` is still true only for the customer's.
        if (busy && open) event.preventDefault();
      })}
      onwa-after-hide={own(() => onClose(saved.current))}
    >
      {load.isPending && <Busy>Reading the connection…</Busy>}
      {load.error && <ErrorCallout title="The connection was not read" error={load.error} />}
      {load.data && (
        <LoginForm
          connection={c}
          draft={load.data.draft}
          keyring={load.data.keyring}
          busy={busy}
          error={run.error}
          without={busy && run.variables.without}
          onCancel={() => {
            attempt.current?.abort();
            setOpen(false);
          }}
          onRun={(login, without) => run.mutate({ login, without })}
        />
      )}
    </wa-dialog>
  );
}

function LoginForm({
  connection: c,
  draft,
  keyring,
  busy,
  without,
  error,
  onCancel,
  onRun,
}: {
  connection: SavedConnection;
  draft: Draft;
  keyring: boolean;
  busy: boolean;
  /** without is that what runs is Connect without one. */
  without: boolean;
  error: unknown;
  onCancel: () => void;
  onRun: (login: Login, without: boolean) => void;
}) {
  const [login, setLogin] = useState<Login>({
    username: draft.source === "url" ? userOf(draft.url) : draft.username,
    password: draft.password,
    tunnel: draft.sshSignIn === "key" ? draft.sshPassphrase : draft.sshPassword,
    store: keyring ? PasswordStore.KEYRING : PasswordStore.UNSPECIFIED,
  });
  const [unnamed] = useState(login.username === "");
  const first = useFocusOnMount<HTMLElementTagNameMap["wa-input"]>();
  const tunnel =
    draft.ssh && draft.sshSignIn !== "agent"
      ? draft.sshSignIn === "key"
        ? "SSH key passphrase"
        : "SSH password"
      : "";
  const submit = () => !busy && onRun(login, false);
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key === "Enter" && !event.isComposing) {
      event.preventDefault();
      submit();
    }
  };
  return (
    <div className="password-dialog-body">
      {unnamed && (
        <wa-input
          ref={first}
          label="Username"
          autocomplete="off"
          spellcheck={false}
          value={login.username}
          disabled={busy}
          onKeyDown={onKeyDown}
          onInput={(e) => setLogin({ ...login, username: typed(e) })}
        >
          <span slot="hint">{toolName[c.importedFrom]}'s file does not say it.</span>
        </wa-input>
      )}
      <wa-input
        ref={unnamed ? undefined : first}
        label="Password"
        type="password"
        password-toggle
        autocomplete="off"
        value={login.password}
        disabled={busy}
        onKeyDown={onKeyDown}
        onInput={(e) => setLogin({ ...login, password: typed(e) })}
      ></wa-input>
      {tunnel !== "" && (
        <wa-input
          label={tunnel}
          type="password"
          password-toggle
          autocomplete="off"
          value={login.tunnel}
          disabled={busy}
          onKeyDown={onKeyDown}
          onInput={(e) => setLogin({ ...login, tunnel: typed(e) })}
        >
          {draft.sshSignIn === "key" && <span slot="hint">Empty for a key that has none.</span>}
        </wa-input>
      )}
      <wa-select
        label="Keep it in"
        value={String(login.store)}
        disabled={busy}
        onInput={(e) =>
          setLogin({
            ...login,
            store: Number((e.target as WaSelect).value) as PasswordStore,
          })
        }
      >
        <wa-option value={String(PasswordStore.KEYRING)} disabled={!keyring}>
          System keyring
        </wa-option>
        <wa-option value={String(PasswordStore.UNSPECIFIED)}>Config file</wa-option>
      </wa-select>
      <p className="text-quiet form-note">
        dbSelect did not read this password from {toolName[c.importedFrom]}. It is saved with the
        connection, so it is asked for once.
      </p>
      {error !== null && <ErrorCallout title="It did not connect" error={error} />}
      <div className="form-actions password-dialog-actions">
        <wa-button appearance="plain" onClick={onCancel}>
          Cancel
        </wa-button>
        <wa-button
          appearance="outlined"
          disabled={busy && !without}
          loading={without}
          onClick={() => !busy && onRun(login, true)}
        >
          Connect without one
        </wa-button>
        <wa-button
          variant="brand"
          disabled={busy && without}
          loading={busy && !without}
          onClick={submit}
        >
          Save and connect
        </wa-button>
      </div>
    </div>
  );
}
