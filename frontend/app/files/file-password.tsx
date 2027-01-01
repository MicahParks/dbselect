import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { useEffect, useState, useSyncExternalStore } from "react";

import { isAccessPath } from "~/access/model";
import { own, reopens, typed } from "~/lib/events";
import { fileName } from "./model";
import { askedPassword } from "./unlock";

/** FilePassword asks for the password of a workbook or an Access database, from any screen that opens one. */
export function FilePassword() {
  const asked = useSyncExternalStore(
    askedPassword.subscribe,
    askedPassword.snapshot,
    askedPassword.snapshot,
  );
  const [password, setPassword] = useState("");
  // The file stays named while the dialog closes.
  const [shown, setShown] = useState("");
  const path = asked?.path;
  useEffect(() => {
    setPassword("");
    if (path !== undefined) {
      setShown(path);
    }
  }, [path]);
  const give = () => {
    if (password !== "" && !asked?.busy) {
      askedPassword.give(password);
    }
  };
  return (
    <wa-dialog
      label={`Password for ${fileName(shown)}`}
      open={asked !== null}
      onwa-hide={own(() => {
        if (askedPassword.snapshot() !== null) {
          askedPassword.give(null);
        }
      })}
      onwa-after-hide={reopens(() => askedPassword.snapshot() !== null)}
    >
      <form
        className="wa-stack wa-gap-m"
        onSubmit={(event) => {
          event.preventDefault();
          give();
        }}
      >
        <wa-input
          type="password"
          password-toggle
          autofocus
          autocomplete="off"
          label="Password"
          value={password}
          onInput={(e) => setPassword(typed(e))}
        >
          <span slot="hint">
            {asked?.wrong ? (
              <span className="field-error" role="alert">
                This password does not open it.
              </span>
            ) : (
              `${
                isAccessPath(shown)
                  ? "This is the database's own password, set in Access."
                  : "This workbook is protected by a password."
              } dbSelect keeps it in memory while the file is open, and saves it nowhere.`
            )}
          </span>
        </wa-input>
      </form>
      <wa-button slot="footer" appearance="plain" onClick={() => askedPassword.give(null)}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        className="cta"
        disabled={password === ""}
        loading={asked?.busy ?? false}
        onClick={give}
      >
        Open
      </wa-button>
    </wa-dialog>
  );
}
