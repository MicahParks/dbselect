import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faKey } from "@fortawesome/sharp-solid-svg-icons/faKey";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { notify } from "~/components/toast";
import { movePasswordsToKeyring, useSettings } from "~/lib/settings";
import { countOf, formatCount } from "~/lib/text";
import { SectionHead } from "./row";

/**
 * inFileText says how many passwords the config file keeps: connections', AI logins', and SSH tunnels', a key's
 * passphrase or a password.
 */
function inFileText(count: number): string {
  return count === 0
    ? "The config file keeps no password."
    : `The config file keeps ${countOf(count, "password")}, in plain text.`;
}

/**
 * Passwords says where the saved connections' passwords are kept, and moves those in the config file to the
 * machine's keyring, all or none.
 */
export function Passwords() {
  const settings = useSettings().data;
  const move = useMutation({
    mutationFn: movePasswordsToKeyring,
    onSuccess: (moved) => notify(`Moved ${countOf(moved, "password")}`),
  });
  if (!settings) {
    return (
      <section className="settings-section">
        <SectionHead title="Passwords" />
        <Busy>Reading the settings…</Busy>
      </section>
    );
  }
  const inFile = settings.filePasswordCount;

  return (
    <section
      className="settings-section"
      aria-labelledby="passwords-title"
      data-busy={move.isPending}
    >
      <SectionHead
        id="passwords-title"
        title="Passwords"
        status={
          inFile === 0 ? (
            <span className="chip chip-success">none in the file</span>
          ) : (
            <span className="chip chip-warning">{formatCount(inFile)} in the file</span>
          )
        }
      />
      <div className="section-body">
        <p key={inFile} className="passwords-count">
          {inFileText(inFile)}
        </p>
        <p className="text-quiet form-note">
          A saved connection keeps its password, its AI login's, and its SSH key's passphrase or SSH
          password in this machine's keyring or in the config file, as its form says. A new one goes
          to the keyring where the machine has one. A password in the keyring is out of the file, so
          out of a backup or a synced folder that holds it.
        </p>
        {!settings.keyringAvailable && (
          <wa-callout variant="warning">
            <span slot="icon">
              <FontAwesomeIcon icon={faTriangleExclamation} />
            </span>
            <strong>No system keyring</strong>
            <div>
              {settings.keyringError}. Passwords are written to the config file in plain text.
            </div>
          </wa-callout>
        )}
        <div className="form-actions">
          <wa-button
            appearance="outlined"
            disabled={inFile === 0 || !settings.keyringAvailable}
            loading={move.isPending}
            onClick={() => !move.isPending && move.mutate()}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faKey} />
            </span>
            Move them to the system keyring
          </wa-button>
        </div>
        {move.error && (
          <ErrorCallout
            title="The passwords were not moved"
            error={move.error}
            onRetry={() => move.mutate()}
          />
        )}
      </div>
    </section>
  );
}
