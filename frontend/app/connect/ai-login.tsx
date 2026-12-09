import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";

import { type EngineTraits, PasswordStore } from "~/gen/dbselect/v1/connection_pb";
import { typed } from "~/lib/events";
import { keyed, loginable, traitsOf, withAILogin, type Draft } from "./draft";
import { SecretFields } from "./secret-fields";

/**
 * AILoginFields is the AI login of a saved connection: a switch, then the login's name and its password, kept as
 * the connection's own is. A URL or a file takes none.
 */
export function AILoginFields({
  draft,
  setDraft,
  engines,
  keyring,
}: {
  draft: Draft;
  setDraft: (change: (d: Draft) => Draft) => void;
  engines: EngineTraits[];
  keyring: boolean;
}) {
  const traits = traitsOf(engines, draft.engine);
  if (traits?.file) {
    return null;
  }
  const set = (patch: Partial<Draft>) => setDraft((d) => ({ ...d, ...patch }));
  const offered = loginable(draft, engines);
  // A JWT sign-in's AI login is a token of its own, whose subject the server maps to a user.
  const jwt = draft.jwt && !draft.kerberos && (traits?.jwt ?? false);
  // An API key's AI login is a key of its own, which names its user.
  const apiKey = keyed(draft, traits);
  return (
    <div className="wa-stack wa-gap-m">
      <wa-switch
        checked={draft.aiLogin && offered}
        disabled={!offered}
        onInput={(e) => {
          const on = (e.target as WaSwitch).checked;
          setDraft((d) => {
            const next = withAILogin(d, on, engines);
            // A login begun on a saved connection goes to the keyring, as a new connection's password does.
            const fresh = on && next.aiUsername === "" && next.aiPassword === "";
            return fresh && keyring ? { ...next, aiPasswordStore: PasswordStore.KEYRING } : next;
          });
        }}
      >
        AI clients sign in as their own login
        <span slot="hint">
          {offered ? (
            <>
              A login that cannot write is the one guarantee an AI client does not write. Make one
              from the connection's menu in the workspace,{" "}
              <strong>Read-only login for AI clients…</strong>, or name one your administrator made.
            </>
          ) : (
            "An AI login takes the Fields tab: a connection saved as a URL signs AI clients in as itself."
          )}
        </span>
      </wa-switch>
      {draft.aiLogin && offered && (
        <div className="field-grid">
          {!apiKey && (
            <wa-input
              label="AI login"
              placeholder={jwt ? "the token's subject" : undefined}
              value={draft.aiUsername}
              autocomplete="off"
              spellcheck={false}
              style={{ gridColumn: "span 3" }}
              onInput={(e) => set({ aiUsername: typed(e) })}
            ></wa-input>
          )}
          <SecretFields
            labels={{
              value: jwt ? "AI login's JWT" : apiKey ? "AI login's API key" : "AI login's password",
              store: "Its password in",
              command: "AI login's command",
            }}
            placeholder="op read op://Prod/db-ai/password"
            secret={{
              value: draft.aiPassword,
              store: draft.aiPasswordStore,
              command: draft.aiPasswordCommand,
            }}
            keyring={keyring}
            set={(s) =>
              set({ aiPassword: s.value, aiPasswordStore: s.store, aiPasswordCommand: s.command })
            }
          />
        </div>
      )}
    </div>
  );
}
