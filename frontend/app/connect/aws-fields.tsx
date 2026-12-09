import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";

import type { EngineTraits } from "~/gen/dbselect/v1/connection_pb";
import { typed } from "~/lib/events";
import type { FieldsProps } from "./field-group";

/**
 * AwsFields are DynamoDB's: a region, an access key or a profile, and an endpoint in place of the region's own, as
 * DynamoDB Local's or a VPC endpoint's. Its TLS mode is https verified, or disable for an endpoint's http.
 */
export function AwsFields({
  draft,
  set,
  traits,
  password,
}: FieldsProps & { traits?: EngineTraits; password: boolean }) {
  const key = draft.awsSignIn === "key";
  return (
    <div className="field-grid">
      <wa-input
        label="Region"
        placeholder="us-east-1"
        value={draft.awsRegion}
        style={{ gridColumn: "span 3" }}
        onInput={(e) => set({ awsRegion: typed(e) })}
      >
        <span slot="hint">Empty takes the profile's region.</span>
      </wa-input>
      <wa-select
        label="Sign in with"
        value={draft.awsSignIn}
        style={{ gridColumn: "span 3" }}
        onInput={(e) =>
          set({ awsSignIn: (e.target as WaSelect).value === "profile" ? "profile" : "key" })
        }
      >
        <wa-option value="key">An access key</wa-option>
        <wa-option value="profile">A profile of the AWS CLI</wa-option>
      </wa-select>
      {key ? (
        <>
          <wa-input
            label="Access key ID"
            autocomplete="off"
            placeholder="AKIA…"
            value={draft.username}
            className="mono-value"
            style={{ gridColumn: "span 3" }}
            onInput={(e) => set({ username: typed(e) })}
          ></wa-input>
          {password && (
            <wa-input
              label="Secret access key"
              type="password"
              password-toggle
              autocomplete="off"
              value={draft.password}
              style={{ gridColumn: "span 3" }}
              onInput={(e) => set({ password: typed(e) })}
            ></wa-input>
          )}
          <wa-input
            label="Session token"
            type="password"
            password-toggle
            autocomplete="off"
            value={draft.awsSessionToken}
            style={{ gridColumn: "span 3" }}
            onInput={(e) => set({ awsSessionToken: typed(e) })}
          >
            <span slot="hint">
              Optional, beside a temporary access key, for Connect once alone: it expires within
              hours. A connection saved for temporary credentials signs in by a profile, which the
              AWS CLI renews.
            </span>
          </wa-input>
        </>
      ) : (
        <wa-input
          label="Profile"
          placeholder="default"
          value={draft.awsProfile}
          className="mono-value"
          style={{ gridColumn: "span 3" }}
          onInput={(e) => set({ awsProfile: typed(e) })}
        >
          <span slot="hint">
            A profile of ~/.aws/config and ~/.aws/credentials: keys, SSO after aws sso login, an
            assumed role, or a credential_process. Empty takes AWS_PROFILE, else default. An assumed
            role and SSO call AWS's STS and sign-in hosts.
          </span>
        </wa-input>
      )}
      <wa-input
        label="Endpoint host"
        placeholder={`dynamodb.${draft.awsRegion || "<region>"}.amazonaws.com`}
        value={draft.host}
        style={{ gridColumn: "span 2" }}
        onInput={(e) => set({ host: typed(e) })}
      >
        <span slot="hint">
          Optional: empty is AWS's own. DynamoDB Local's is localhost, its port 8000 and TLS
          disable; a VPC endpoint's is its DNS name.
        </span>
      </wa-input>
      <wa-input
        label="Port"
        type="number"
        min={1}
        max={65535}
        placeholder={String(traits?.defaultPort ?? "")}
        value={draft.port}
        disabled={draft.host.trim() === ""}
        onInput={(e) => set({ port: typed(e) })}
      ></wa-input>
      <wa-select
        key={draft.engine}
        label="TLS"
        value={draft.tlsMode}
        style={{ gridColumn: "span 3" }}
        onInput={(e) => set({ tlsMode: String((e.target as WaSelect).value) })}
      >
        <wa-option value="">default (verify)</wa-option>
        {(traits?.tlsModes ?? []).map((mode) => (
          <wa-option
            key={mode}
            value={mode}
            disabled={mode === "disable" && draft.host.trim() === ""}
          >
            {mode}
          </wa-option>
        ))}
        <span slot="hint">HTTPS, its certificate verified; disable is an endpoint's http.</span>
      </wa-select>
    </div>
  );
}
