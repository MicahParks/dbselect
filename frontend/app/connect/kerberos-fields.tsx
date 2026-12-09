import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";

import { KerberosCredentials, type EngineTraits } from "~/gen/dbselect/v1/connection_pb";
import { typed } from "~/lib/events";
import { derivedPrincipal } from "./draft";
import type { FieldsProps } from "./field-group";

/**
 * KerberosFields are a Kerberos sign-in's, as DBeaver's: the principal, its realm and KDC or a krb5.conf, and how it
 * proves itself, and the server's principal where the engine derives one from the host. The server maps the principal
 * to its database user.
 */
export function KerberosFields({ draft, set, traits }: FieldsProps & { traits?: EngineTraits }) {
  const cache = draft.kerberosCredentials === KerberosCredentials.TICKET_CACHE;
  return (
    <>
      <wa-select
        label="Credentials"
        value={String(draft.kerberosCredentials)}
        style={{ gridColumn: "span 3" }}
        onInput={(e) =>
          set({
            kerberosCredentials: Number((e.target as WaSelect).value) as KerberosCredentials,
          })
        }
      >
        <wa-option value={String(KerberosCredentials.TICKET_CACHE)}>kinit's ticket cache</wa-option>
        <wa-option value={String(KerberosCredentials.PASSWORD)}>The principal's password</wa-option>
        <wa-option value={String(KerberosCredentials.KEYTAB)}>A keytab</wa-option>
        <span slot="hint">
          {cache
            ? "The ticket kinit got, from the file KRB5CCNAME names, else /tmp/krb5cc_ and your user's id. A kernel keyring's or KCM's cache is not read."
            : "dbSelect asks the KDC for a ticket itself, in pure Go: no kinit is needed."}
        </span>
      </wa-select>
      <wa-input
        label="Principal"
        placeholder={cache ? "the ticket cache's" : "user@EXAMPLE.COM"}
        value={draft.kerberosPrincipal}
        style={{ gridColumn: "span 2" }}
        onInput={(e) => set({ kerberosPrincipal: typed(e) })}
      ></wa-input>
      <wa-input
        label="Realm"
        placeholder="the principal's"
        value={draft.kerberosRealm}
        onInput={(e) => set({ kerberosRealm: typed(e) })}
      ></wa-input>
      {draft.kerberosCredentials === KerberosCredentials.KEYTAB && (
        <wa-input
          label="Keytab"
          placeholder="~/user.keytab"
          value={draft.kerberosKeytab}
          className="mono-value"
          style={{ gridColumn: "span 3" }}
          onInput={(e) => set({ kerberosKeytab: typed(e) })}
        ></wa-input>
      )}
      <wa-input
        label="KDC"
        placeholder="kdc.example.com:88"
        value={draft.kerberosKdc}
        style={{ gridColumn: "span 3" }}
        onInput={(e) => set({ kerberosKdc: typed(e) })}
      >
        <span slot="hint">
          The realm's key distribution center; empty reads the KDC from a krb5.conf.
        </span>
      </wa-input>
      {draft.kerberosKdc === "" && (
        <wa-input
          label="krb5.conf"
          placeholder="/etc/krb5.conf"
          value={draft.kerberosConfig}
          className="mono-value"
          style={{ gridColumn: "span 3" }}
          onInput={(e) => set({ kerberosConfig: typed(e) })}
        >
          <span slot="hint">Empty is the file KRB5_CONFIG names, else /etc/krb5.conf.</span>
        </wa-input>
      )}
      {traits?.kerberosServicePrincipal && (
        <wa-input
          label="Server principal"
          placeholder={derivedPrincipal(traits, draft)}
          value={draft.kerberosServicePrincipal}
          className="mono-value"
          style={{ gridColumn: "span 3" }}
          onInput={(e) => set({ kerberosServicePrincipal: typed(e) })}
        >
          <span slot="hint">
            Empty is the one named from the host, as shown. Name the server's own where the host is
            an IP address, an alias, or a listener.
          </span>
        </wa-input>
      )}
    </>
  );
}
