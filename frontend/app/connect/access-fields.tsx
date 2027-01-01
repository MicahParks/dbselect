import "@awesome.me/webawesome-pro/dist/components/input/input.js";

import { typed } from "~/lib/events";
import type { FieldsProps } from "./field-group";
import { FilePath } from "./fields";

/** AccessFields are an Access database: its file on this machine, and its password unless a command prints it. */
export function AccessFields({ draft, set, password }: FieldsProps & { password: boolean }) {
  return (
    <>
      <FilePath
        kind="access"
        label="Database file"
        placeholder="~/data/shop.accdb"
        hint="An .accdb or .mdb file on this machine. dbSelect opens it read-only, needs no Access or driver, and never writes to it."
        value={draft.file}
        onChange={(file) => set({ file })}
      />
      {password && (
        <wa-input
          label="Password"
          type="password"
          password-toggle
          autocomplete="off"
          value={draft.password}
          onInput={(e) => set({ password: typed(e) })}
        >
          <span slot="hint">
            The database's own, set in Access. Empty for a file that has none.
          </span>
        </wa-input>
      )}
    </>
  );
}
