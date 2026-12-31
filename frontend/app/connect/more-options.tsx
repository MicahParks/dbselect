import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { useState } from "react";

import { PasswordStore, type EngineTraits } from "~/gen/dbselect/v1/connection_pb";
import { engineText } from "~/lib/engine";
import { own, typed } from "~/lib/events";
import { colorText, markOf } from "~/lib/mark";
import { AILoginFields } from "./ai-login";
import { ColorField } from "./color-field";
import {
  holdsReadOnly,
  keepsPassword,
  knownPooler,
  pooled,
  traitsOf,
  withPooler,
  withReadOnly,
  type Draft,
} from "./draft";
import type { FieldsProps } from "./field-group";
import { CommandDocs, CommandField } from "./fields";
import { StoreOptions } from "./secret-fields";
import { SshFields } from "./ssh-fields";

/**
 * MoreOptions is the fold of what most connections never change: where the password is kept and the command that
 * prints it, the SSH tunnel, the pooler, a read-only session, a confirm before writes, the color, and the AI login.
 * It says in chips what it holds while shut, and starts open on a connection that sets any of it.
 */
export function MoreOptions({
  draft,
  set,
  setDraft,
  engines,
  keyring,
  byCommand,
  inKeyring,
}: FieldsProps & {
  setDraft: (change: (d: Draft) => Draft) => void;
  engines: EngineTraits[];
  keyring: { available: boolean; error: string };
  /** byCommand is a password a command prints, inKeyring one kept in the keyring. */
  byCommand: boolean;
  inKeyring: boolean;
}) {
  // It starts open on what already holds one, so an edit shows what it is changing.
  const [open, setOpen] = useState(
    () =>
      (draft.ssh && !traitsOf(engines, draft.engine)?.file) ||
      draft.pooler ||
      draft.readOnly ||
      draft.confirmWrites ||
      draft.kind !== "" ||
      draft.color !== "" ||
      draft.aiLogin ||
      draft.passwordStore === PasswordStore.COMMAND,
  );
  const traits = traitsOf(engines, draft.engine);
  const lockable = holdsReadOnly(engines, draft.engine);
  const throughPooler = pooled(draft, engines);
  const known = knownPooler(draft);
  const password = keepsPassword(draft, engines);
  const chips = moreSummary(draft, {
    file: traits?.file ?? false,
    byCommand,
    inKeyring,
    password,
  });

  return (
    <wa-details
      className="form-more"
      open={open}
      onwa-show={own(() => setOpen(true))}
      onwa-hide={own(() => setOpen(false))}
    >
      <span slot="summary" className="form-more-summary">
        <span>More options</span>
        <span className="form-more-chips">
          {chips.map((word) => (
            <span key={word} className="chip">
              {word}
            </span>
          ))}
          {draft.color !== "" && (
            <span className="chip chip-name">
              <span className="mark-swatch" aria-hidden="true" {...markOf(draft.color)}></span>
              {colorText(draft.color).toLowerCase()}
            </span>
          )}
        </span>
      </span>
      <div className="form-section">
        {password && (
          <wa-select
            label="Store password in"
            value={String(draft.passwordStore)}
            onInput={(e) =>
              set({ passwordStore: Number((e.target as WaSelect).value) as PasswordStore })
            }
          >
            <StoreOptions keyring={keyring.available} />
            <span slot="hint">
              {byCommand
                ? "dbSelect runs the command each time it opens the saved connection and takes the password it prints. The config file keeps the command and no password."
                : inKeyring
                  ? "A saved connection's password is kept in this machine's keyring, under the connection's name, and the config file holds none."
                  : "A saved connection's password is written to dbSelect's config file in plain text."}
              {!keyring.available && ` The system keyring is not offered: ${keyring.error}.`}
              {!byCommand && (
                <>
                  {" "}
                  A password manager such as 1Password is read with a command:{" "}
                  <CommandDocs>how to write one</CommandDocs>.
                </>
              )}
            </span>
          </wa-select>
        )}

        {byCommand && <CommandField draft={draft} set={set} />}

        {!traits?.file && <SshFields draft={draft} set={set} keyring={keyring.available} />}

        {traits?.pooler && (
          <wa-switch
            checked={draft.pooler}
            onInput={(e) => setDraft((d) => withPooler(d, (e.target as WaSwitch).checked, engines))}
          >
            Through a connection pooler
            <span slot="hint">
              {known !== "" &&
                (draft.pooler
                  ? `On: the host is ${known}, in transaction mode. `
                  : `The host is ${known}, in transaction mode: turn this on. `)}
              For PgBouncer, Supavisor, or RDS Proxy in transaction mode: dbSelect prepares no
              statement by name, and refuses one whose effect would outlast its transaction, such as
              a SET or a temporary table.{" "}
              <a href="/docs/postgresql#hosted" target="_blank" rel="noreferrer">
                Hosted PostgreSQL
              </a>
            </span>
          </wa-switch>
        )}

        <wa-switch
          checked={draft.readOnly}
          disabled={!lockable || throughPooler}
          onInput={(e) => setDraft((d) => withReadOnly(d, (e.target as WaSwitch).checked, engines))}
        >
          Read-only
          <span slot="hint">
            {!lockable
              ? `${engineText(draft.engine).name} cannot hold a session read-only: give the connection a login that cannot write.`
              : throughPooler
                ? "A pooler cannot hold a session read-only, since it lends each transaction whichever of its server connections is free: give the connection a login that cannot write."
                : "The database refuses every write for as long as the connection is open."}
          </span>
        </wa-switch>

        <wa-switch
          checked={draft.confirmWrites}
          onInput={(e) => set({ confirmWrites: (e.target as WaSwitch).checked })}
        >
          Confirm writes
          <span slot="hint">
            dbSelect asks before it runs anything that may write on this connection from its window:
            a statement in the SQL editor, a commit of edited rows, a change to a table's structure,
            an import, a restore. It shows what will run first. AI clients are not asked here: their
            writes are held by Approve each write, on the AI clients page.
          </span>
        </wa-switch>

        <wa-input
          label="Kind"
          className="mono-value"
          placeholder="billing"
          autocomplete="off"
          spellcheck={false}
          value={draft.kind}
          onInput={(e) => set({ kind: typed(e) })}
        >
          <span slot="hint">
            A word for what it connects to. A query, a chart, or a dashboard kept as a file names it
            in place of the connection, so the file is offered on every connection of the kind.
          </span>
        </wa-input>

        <ColorField color={draft.color} onChange={(color) => set({ color })} />

        <AILoginFields
          draft={draft}
          setDraft={setDraft}
          engines={engines}
          keyring={keyring.available}
        />
      </div>
    </wa-details>
  );
}

/**
 * moreSummary says what More options holds while it is folded, so nothing set is out of sight: where the
 * password is kept, a tunnel, a pooler, a read-only session, a confirm before writes, an AI login. The color is
 * its own chip, drawn with its swatch.
 */
function moreSummary(
  draft: Draft,
  is: { file: boolean; byCommand: boolean; inKeyring: boolean; password: boolean },
): string[] {
  const words: string[] = [];
  if (is.password) {
    words.push(
      is.byCommand
        ? "password by command"
        : is.inKeyring
          ? "password in keyring"
          : "password in file",
    );
  }
  if (!is.file && draft.ssh) {
    words.push(draft.sshHost.trim() === "" ? "ssh" : `ssh ${draft.sshHost.trim()}`);
  }
  if (draft.pooler) {
    words.push("pooler");
  }
  if (draft.readOnly) {
    words.push("read-only");
  }
  if (draft.confirmWrites) {
    words.push("confirm writes");
  }
  if (draft.kind.trim() !== "") {
    words.push(`kind ${draft.kind.trim()}`);
  }
  if (draft.aiLogin) {
    words.push("AI login");
  }
  return words;
}
