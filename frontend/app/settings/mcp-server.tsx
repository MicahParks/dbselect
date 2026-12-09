import "@awesome.me/webawesome-pro/dist/components/spinner/spinner.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { clone } from "@bufbuild/protobuf";
import { faSignalStream } from "@fortawesome/sharp-solid-svg-icons/faSignalStream";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useState } from "react";

import type { UpdateSettingsResponse } from "~/gen/dbselect/v1/config_service_pb";
import { SettingsSchema, type Settings } from "~/gen/dbselect/v1/settings_pb";
import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { notify } from "~/components/toast";
import { errorMessage } from "~/lib/api";
import { saveSettings, useSettings } from "~/lib/settings";
import { ApplyRow } from "./apply-row";
import { blamed } from "./fields";
import { SettingRow } from "./row";
import { Step } from "./step";

/** Part is one of the MCP server's three settings, each saved as it is set. */
type Part = "server" | "token" | "address";
type Patch = Partial<Pick<Settings, "mcpEnabled" | "mcpAuth" | "mcpListenAddr">>;

const ADDRESS = [{ key: "mcpListenAddr" }];

/** servedAt is the host and port of the address the MCP server serves at. */
function servedAt(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
}

function notSaved(part: Part, patch: Patch): string {
  switch (part) {
    case "server":
      return patch.mcpEnabled
        ? "The MCP server was not turned on"
        : "The MCP server was not turned off";
    case "token":
      return "The token's setting was not saved";
    case "address":
      return "The listen address was not saved";
  }
}

/** announce says what a save did to the server, where the page's own marks may be out of sight. */
function announce(part: Part, saved: UpdateSettingsResponse) {
  const now = saved.settings;
  if (!now) {
    return;
  }
  if (now.mcpEnabled && saved.mcpError !== "") {
    notify("Saved, but the server is not listening: step 1 says why", "warning", 6000);
  } else if (part === "token") {
    notify(now.mcpAuth ? "The token is required" : "The token is no longer required");
  } else if (!now.mcpEnabled) {
    notify(part === "server" ? "The MCP server is off" : "Listen address saved");
  } else {
    notify(`Serving on ${servedAt(saved.mcpUrl)}`);
  }
}

/**
 * McpServer is the first step to an AI client: the MCP server's switch, where it listens, and whether it asks
 * for the token. Each is saved as it is set, so the page always shows the server as it is.
 */
export function McpServer() {
  const { data } = useSettings();
  if (!data?.settings || !data.defaults) {
    return (
      <Step number={1} title="Turn on the server">
        <Busy>Reading the settings…</Busy>
      </Step>
    );
  }
  return (
    <Server
      settings={data.settings}
      defaults={data.defaults}
      url={data.mcpUrl}
      listenError={data.mcpError}
    />
  );
}

function Server({
  settings,
  defaults,
  url,
  listenError,
}: {
  settings: Settings;
  defaults: Settings;
  url: string;
  listenError: string;
}) {
  const [address, setAddress] = useState(settings.mcpListenAddr);
  // A switch keeps the side it was flipped to. A save that failed draws each again, as it is saved.
  const [failures, setFailures] = useState(0);
  const [flash, setFlash] = useState<Record<Part, number>>({ server: 0, token: 0, address: 0 });
  const change = useMutation({
    mutationFn: ({ patch }: { part: Part; patch: Patch }) =>
      saveSettings(Object.assign(clone(SettingsSchema, settings), patch)),
    onSuccess: (saved, { part }) => {
      if (part === "address" && saved.settings) {
        setAddress(saved.settings.mcpListenAddr);
      }
      setFlash((f) => ({ ...f, [part]: f[part] + 1 }));
      announce(part, saved);
    },
    onError: () => setFailures((n) => n + 1),
  });
  const doing = change.isPending ? change.variables.part : undefined;
  const set = (part: Part, patch: Patch) => {
    if (!change.isPending) {
      change.mutate({ part, patch });
    }
  };

  const moved = address.trim() !== defaults.mcpListenAddr;
  const failed = change.isError ? change.variables : undefined;
  const refusal =
    failed?.part === "address" && blamed(ADDRESS, errorMessage(change.error))
      ? errorMessage(change.error)
      : undefined;
  return (
    <Step
      number={1}
      title="Turn on the server"
      status={
        change.isPending ? (
          <span className="busy">
            <wa-spinner></wa-spinner>
            Applying…
          </span>
        ) : url !== "" ? (
          <span className="chip chip-success pop">
            <FontAwesomeIcon icon={faSignalStream} /> Serving on {servedAt(url)}
          </span>
        ) : settings.mcpEnabled ? (
          <span className="chip chip-danger pop">Cannot listen</span>
        ) : (
          <span className="chip">Off</span>
        )
      }
    >
      <div className="setting-list">
        <SettingRow
          control="switch"
          name="MCP server"
          hint="Serve dbSelect's MCP server on this machine, so AI clients here can reach the connections turned on in step 2. Off, nothing listens."
          busy={doing === "server"}
          flash={flash.server}
        >
          <wa-switch
            key={failures}
            checked={settings.mcpEnabled}
            disabled={change.isPending}
            onInput={(e) => set("server", { mcpEnabled: (e.target as WaSwitch).checked })}
          >
            <span className="wa-visually-hidden">MCP server</span>
          </wa-switch>
        </SettingRow>
        <ApplyRow
          name="Listen address"
          hint="The host and port the server listens on: this machine's own, localhost or a loopback address."
          value={address}
          saved={settings.mcpListenAddr}
          standard={defaults.mcpListenAddr}
          placeholder={defaults.mcpListenAddr}
          refusal={refusal}
          busy={doing === "address"}
          blocked={change.isPending && doing !== "address"}
          flash={flash.address}
          marks={moved && <span className="chip">custom</span>}
          onChange={(value) => {
            setAddress(value);
            if (change.isError) {
              change.reset();
            }
          }}
          onApply={(mcpListenAddr) => set("address", { mcpListenAddr })}
        />
        <SettingRow
          control="switch"
          name="Require the token"
          hint="An AI client sends the token of step 3 with each call. Off, every program on this machine can call the server."
          mark={settings.mcpAuth ? undefined : "custom"}
          marks={!settings.mcpAuth && <span className="chip chip-warning">not required</span>}
          busy={doing === "token"}
          flash={flash.token}
        >
          <wa-switch
            key={failures}
            checked={settings.mcpAuth}
            disabled={change.isPending}
            onInput={(e) => set("token", { mcpAuth: (e.target as WaSwitch).checked })}
          >
            <span className="wa-visually-hidden">Require the token</span>
          </wa-switch>
        </SettingRow>
      </div>
      {settings.mcpEnabled && listenError !== "" && !change.isPending && (
        <ErrorCallout
          title="The MCP server cannot listen"
          error={new Error(listenError)}
          onRetry={() => set("server", {})}
        >
          <span className="callout-next">
            If another program holds the port, give the server another in Listen address.
          </span>
        </ErrorCallout>
      )}
      {failed && refusal === undefined && (
        <ErrorCallout
          title={notSaved(failed.part, failed.patch)}
          error={change.error}
          onRetry={() => change.mutate(failed)}
        />
      )}
    </Step>
  );
}
