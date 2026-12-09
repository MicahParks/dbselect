import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { useQuery } from "@tanstack/react-query";

import { client, errorMessage } from "~/lib/api";
import { typed } from "~/lib/events";
import { withAlias } from "./draft";
import type { FieldsProps } from "./field-group";

/**
 * TnsFields pick an Oracle TNS alias from a tnsnames.ora on this machine, in place of the host, port, and service: its
 * directory, the wallet's where it is empty, else TNS_ADMIN's, and the alias, whose TCPS sets the TLS mode.
 */
export function TnsFields({ draft, set }: FieldsProps) {
  const tnsAdmin = draft.tnsAdmin.trim();
  const wallet = draft.wallet.trim();
  const read = useQuery({
    queryKey: ["tnsAliases", tnsAdmin, wallet],
    queryFn: () => client.listTnsAliases({ tnsAdmin, wallet }),
    staleTime: 0,
  });
  const aliases = read.data?.aliases ?? [];
  const listed = aliases.some((a) => a.name === draft.tnsAlias);
  return (
    <>
      <wa-input
        label="tnsnames.ora directory"
        placeholder={wallet || "TNS_ADMIN"}
        value={draft.tnsAdmin}
        className="mono-value"
        style={{ gridColumn: "span 3" }}
        onInput={(e) => set({ tnsAdmin: typed(e) })}
      >
        <span slot="hint">
          {read.isError
            ? errorMessage(read.error)
            : read.data
              ? `Read from ${read.data.path}.`
              : "Empty is the wallet's directory, else the one TNS_ADMIN names."}
        </span>
      </wa-input>
      <wa-select
        label="Alias"
        placeholder={aliases.length === 0 ? "No alias read" : "Pick an alias"}
        value={draft.tnsAlias}
        style={{ gridColumn: "span 3" }}
        onInput={(e) => {
          const picked = aliases.find((a) => a.name === (e.target as WaSelect).value);
          if (picked) {
            set(withAlias(draft, picked));
          }
        }}
      >
        {!listed && draft.tnsAlias !== "" && (
          <wa-option value={draft.tnsAlias}>{draft.tnsAlias}</wa-option>
        )}
        {aliases.map((a) => (
          <wa-option key={a.name} value={a.name} label={a.name}>
            {a.name}
            <span slot="end" className="text-quiet mono">
              {a.host}:{a.port}/{a.service}
              {a.tls && " TCPS"}
            </span>
          </wa-option>
        ))}
      </wa-select>
    </>
  );
}
