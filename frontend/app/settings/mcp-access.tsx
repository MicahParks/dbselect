import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import "@awesome.me/webawesome-pro/dist/components/radio/radio.js";
import type WaRadioGroup from "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import { faLock } from "@fortawesome/sharp-solid-svg-icons/faLock";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faShieldHalved } from "@fortawesome/sharp-solid-svg-icons/faShieldHalved";
import { faUserShield } from "@fortawesome/sharp-solid-svg-icons/faUserShield";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate } from "react-router";

import { openDecidedAiWrites } from "~/components/ai-writes";
import { ErrorCallout } from "~/components/error-callout";
import { EmptyState } from "~/components/feedback";
import { notify } from "~/components/toast";
import {
  McpAccess,
  type EngineTraits,
  type SavedConnection,
} from "~/gen/dbselect/v1/connection_pb";
import { FILTER_FROM } from "~/connect/saved-card";
import { configClient } from "~/lib/api";
import { savedLetters } from "~/files/letters";
import { engineName } from "~/lib/engine";
import { typed } from "~/lib/events";
import { useMedia } from "~/lib/media";
import { accessAllowed, accessLevels, accessText, aiReadOnly, asksToRead } from "~/lib/mcp";
import { McpDumpFolder } from "./mcp-dump-folder";
import { Step } from "./step";

/** turnedOn are the saved connections an AI client can see. */
export function turnedOn(saved: SavedConnection[]): SavedConnection[] {
  return saved.filter((c) => c.mcpAccess !== McpAccess.UNSPECIFIED);
}

/**
 * McpAccessList is the second step to an AI client: what it may do with each saved connection, off until it is
 * turned on. A level is saved as it is picked.
 */
export function McpAccessList({
  saved,
  engines,
  onChanged,
}: {
  saved: SavedConnection[];
  engines: EngineTraits[];
  onChanged: () => void;
}) {
  const navigate = useNavigate();
  const narrow = useMedia("(width < 34rem)");
  const [filter, setFilter] = useState("");
  // A radio group keeps the level picked in it. A save that failed draws each again, with the level that is saved.
  const [failures, setFailures] = useState(0);
  const [flash, setFlash] = useState({ name: "", round: 0 });
  const change = useMutation({
    // The whole entry is read and saved again: an update replaces it, password included.
    mutationFn: async ({ name, access }: { name: string; access: McpAccess }) => {
      const { connection } = await configClient.getSavedConnection({ name });
      if (!connection) {
        throw new Error(`no saved connection named ${name}`);
      }
      await configClient.updateSavedConnection({
        name,
        connection: { ...connection, mcpAccess: access },
      });
    },
    onSuccess: (_, { name, access }) => {
      setFlash((f) => ({ name, round: f.round + 1 }));
      notify(`AI access to ${name}: ${accessText[access]}`);
    },
    onError: () => setFailures((n) => n + 1),
    onSettled: onChanged,
  });
  const on = turnedOn(saved).length;
  const needle = filter.trim().toLowerCase();
  const shown = saved.filter(
    (c) => needle === "" || `${c.name} ${engineName(c.engine)}`.toLowerCase().includes(needle),
  );

  return (
    <Step
      number={2}
      title="Choose what AI clients may reach"
      status={
        saved.length > 0 &&
        (on === 0 ? (
          <span className="chip">none on</span>
        ) : (
          <span key={on} className="chip chip-success pop">
            {on} of {saved.length} on
          </span>
        ))
      }
    >
      <p className="step-lead">
        An AI client sees a saved connection only once it is turned on here. Read-only runs one
        statement at a time and the database refuses a write. Approve each write lets the client
        read the same way, and holds every write in dbSelect's window until you approve or refuse
        it. Read and write lets the client change data and structure unasked. A change applies to
        its next call.
      </p>
      {saved.length === 0 ? (
        <div className="settings-empty">
          <EmptyState
            icon={faPlug}
            title="No saved connection yet"
            actions={
              <wa-button variant="brand" onClick={() => void navigate("/connect/new")}>
                <span slot="start">
                  <FontAwesomeIcon icon={faPlus} />
                </span>
                New connection
              </wa-button>
            }
          >
            An AI client reaches a database by the name of a saved connection. Save one, then turn
            it on here.
          </EmptyState>
        </div>
      ) : (
        <>
          {saved.length >= FILTER_FROM && (
            <wa-input
              className="access-filter label-hidden"
              label="Filter"
              placeholder="Filter by name or engine…"
              type="search"
              size="s"
              with-clear
              value={filter}
              onInput={(e) => setFilter(typed(e))}
            >
              <span slot="start">
                <FontAwesomeIcon icon={faMagnifyingGlass} />
              </span>
            </wa-input>
          )}
          <ul className="access-list" aria-label="AI access of each saved connection">
            {shown.map((c) => {
              const enforced = aiReadOnly(engines, c.engine);
              const asking =
                asksToRead(engines, c.engine) && c.mcpAccess === McpAccess.APPROVE_WRITES;
              const guarded = enforced || c.mcpLogin !== undefined;
              const failed = change.isError && change.variables.name === c.name;
              return (
                <li
                  key={c.name}
                  className="access-row"
                  data-busy={change.isPending && change.variables.name === c.name}
                >
                  {flash.name === c.name && <span key={flash.round} className="setting-flash" />}
                  <span className="engine-mark" aria-hidden="true">
                    {savedLetters(c)}
                  </span>
                  <div className="access-row-text">
                    <span className="access-row-name">{c.name}</span>
                    <span className="access-row-facts">
                      <span className="eyebrow">{engineName(c.engine)}</span>
                      {c.readOnly && (
                        <span className="chip chip-warning">
                          <FontAwesomeIcon icon={faLock} /> read-only
                        </span>
                      )}
                      {c.mcpLogin && (
                        <span className="chip">
                          <FontAwesomeIcon icon={faUserShield} /> AI login
                        </span>
                      )}
                    </span>
                    {(!guarded || c.readOnly || asking) && (
                      <span className="access-row-why">
                        {!guarded &&
                          `${engineName(c.engine)} cannot enforce read-only for an AI client: Read-only is offered once the connection has an AI login of its own. `}
                        {asking &&
                          !c.readOnly &&
                          "Approve each write asks you for a read too: the database can't refuse every write in one. "}
                        {c.readOnly &&
                          "The connection is read-only: an AI client cannot be given writing."}
                      </span>
                    )}
                  </div>
                  <wa-radio-group
                    key={`${c.name} ${failures}`}
                    className="access-levels label-hidden"
                    label={`AI access to ${c.name}`}
                    orientation={narrow ? "vertical" : "horizontal"}
                    size="s"
                    value={String(c.mcpAccess)}
                    disabled={change.isPending}
                    onInput={(e) =>
                      change.mutate({
                        name: c.name,
                        access: Number((e.target as WaRadioGroup).value) as McpAccess,
                      })
                    }
                  >
                    {accessLevels.map((level) => (
                      <wa-radio
                        key={level}
                        appearance="button"
                        value={String(level)}
                        disabled={!accessAllowed(level, c.readOnly, guarded)}
                      >
                        {accessText[level]}
                      </wa-radio>
                    ))}
                  </wa-radio-group>
                  {failed && (
                    <div className="access-row-error">
                      <ErrorCallout
                        title="AI access was not changed"
                        error={change.error}
                        onRetry={() => change.mutate(change.variables)}
                      />
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
          {shown.length === 0 && (
            <p className="text-quiet form-note">No saved connection matches “{filter.trim()}”.</p>
          )}
        </>
      )}
      {saved.some((c) => c.mcpAccess === McpAccess.APPROVE_WRITES) && (
        <div className="form-actions">
          <wa-button appearance="plain" onClick={openDecidedAiWrites}>
            AI writes…
          </wa-button>
        </div>
      )}
      <McpDumpFolder />
      <wa-callout variant="neutral">
        <span slot="icon">
          <FontAwesomeIcon icon={faShieldHalved} />
        </span>
        For certainty that an AI client cannot write, give the connection a database user that
        cannot. The database's own refusal is what read-only relies on. A superuser, or a MySQL user
        with FILE or SUPER, can still end other sessions and read or write the server's files: the
        workspace marks such a login. dbSelect writes a login that can only read: open the
        connection, then <strong>Read-only login for AI clients…</strong> in its menu.{" "}
        <a href="/docs/ai-clients#what-read-only-means" target="_blank" rel="noreferrer">
          What read-only means
        </a>
      </wa-callout>
    </Step>
  );
}
