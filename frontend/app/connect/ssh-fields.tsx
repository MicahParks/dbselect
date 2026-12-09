import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import "@awesome.me/webawesome-pro/dist/components/radio/radio.js";
import type WaRadioGroup from "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import { faServer } from "@fortawesome/sharp-solid-svg-icons/faServer";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { own, typed } from "~/lib/events";
import type { Draft } from "./draft";
import type { FieldsProps } from "./field-group";
import { SecretFields } from "./secret-fields";

/** SIGN_IN_HINTS say how every host of the route signs in, by each choice of Sign in with. */
const SIGN_IN_HINTS: Record<Draft["sshSignIn"], string> = {
  agent:
    "The agent's keys, then the alias's IdentityFile or ssh's default keys that need no passphrase.",
  key: "The key file alone signs in at every host; the agent is not asked.",
  password:
    "The password alone signs in at every host, jump hosts included, and answers a server that asks for it by keyboard-interactive; the agent is not asked.",
};

/**
 * SshFields are the SSH tunnel: the SSH server, the jump hosts before it, and how every hop signs in, by the agent,
 * by a key file whose passphrase is kept as a password is, or by a password kept so.
 */
export function SshFields({ draft, set, keyring }: FieldsProps & { keyring: boolean }) {
  return (
    <wa-details
      open={draft.ssh}
      onwa-show={own(() => set({ ssh: true }))}
      onwa-hide={own(() => set({ ssh: false }))}
    >
      <span slot="summary">
        <FontAwesomeIcon icon={faServer} /> SSH tunnel
      </span>
      <div className="wa-stack wa-gap-m">
        <p className="text-quiet" style={{ margin: 0 }}>
          Reach the database through an SSH server, and through jump hosts before it. Every host
          signs in with your ssh-agent's keys, a key file, or a password, and its host key is
          checked against known_hosts.
        </p>
        <div className="field-grid">
          <wa-input
            label="SSH host"
            placeholder="bastion.example.com"
            value={draft.sshHost}
            style={{ gridColumn: "span 2" }}
            onInput={(e) => set({ sshHost: typed(e) })}
          >
            <span slot="hint">A host name or a Host alias from the server's ~/.ssh/config.</span>
          </wa-input>
          <wa-input
            label="SSH port"
            type="number"
            min={1}
            max={65535}
            placeholder="22"
            value={draft.sshPort}
            onInput={(e) => set({ sshPort: typed(e) })}
          ></wa-input>
          <wa-input
            label="SSH user"
            value={draft.sshUser}
            style={{ gridColumn: "span 3" }}
            onInput={(e) => set({ sshUser: typed(e) })}
          >
            <span slot="hint">Empty uses the alias's User, then the account running dbSelect.</span>
          </wa-input>
          <wa-input
            label="Jump hosts"
            placeholder="ops@edge.example.com:2222, bastion2"
            value={draft.sshJump}
            autocomplete="off"
            spellcheck={false}
            style={{ gridColumn: "span 3" }}
            onInput={(e) => set({ sshJump: typed(e) })}
          >
            <span slot="hint">
              The hosts the SSH host is reached through, first hop first, comma separated, each
              user@host:port or an alias. Empty uses the alias's ProxyJump or ProxyCommand.
            </span>
          </wa-input>
          <wa-radio-group
            label="Sign in with"
            orientation="horizontal"
            value={draft.sshSignIn}
            style={{ gridColumn: "span 3" }}
            onInput={(e) =>
              set({ sshSignIn: (e.target as WaRadioGroup).value as Draft["sshSignIn"] })
            }
          >
            <wa-radio value="agent">SSH agent</wa-radio>
            <wa-radio value="key">Key file</wa-radio>
            <wa-radio value="password">Password</wa-radio>
            <span slot="hint">{SIGN_IN_HINTS[draft.sshSignIn]}</span>
          </wa-radio-group>
          {draft.sshSignIn === "key" && (
            <>
              <wa-input
                label="Key file"
                placeholder="~/.ssh/id_ed25519"
                value={draft.sshKeyFile}
                className="mono-value"
                autocomplete="off"
                spellcheck={false}
                style={{ gridColumn: "span 3" }}
                onInput={(e) => set({ sshKeyFile: typed(e) })}
              >
                <span slot="hint">A private key's path on this machine, OpenSSH or PEM.</span>
              </wa-input>
              <SecretFields
                labels={{
                  value: "Passphrase",
                  store: "Its passphrase in",
                  command: "Passphrase command",
                }}
                hint="Empty for a key that has none."
                placeholder="op read op://Prod/ssh-key/password"
                secret={{
                  value: draft.sshPassphrase,
                  store: draft.sshPassphraseStore,
                  command: draft.sshPassphraseCommand,
                }}
                keyring={keyring}
                set={(s) =>
                  set({
                    sshPassphrase: s.value,
                    sshPassphraseStore: s.store,
                    sshPassphraseCommand: s.command,
                  })
                }
              />
            </>
          )}
          {draft.sshSignIn === "password" && (
            <SecretFields
              labels={{
                value: "SSH password",
                store: "SSH password in",
                command: "SSH password command",
              }}
              placeholder="op read op://Prod/bastion/password"
              secret={{
                value: draft.sshPassword,
                store: draft.sshPasswordStore,
                command: draft.sshPasswordCommand,
              }}
              keyring={keyring}
              set={(s) =>
                set({
                  sshPassword: s.value,
                  sshPasswordStore: s.store,
                  sshPasswordCommand: s.command,
                })
              }
            />
          )}
        </div>
      </div>
    </wa-details>
  );
}
