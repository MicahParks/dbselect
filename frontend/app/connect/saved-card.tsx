import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import { faArrowRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRight";
import { faCopy } from "@fortawesome/sharp-solid-svg-icons/faCopy";
import { faEllipsisVertical } from "@fortawesome/sharp-solid-svg-icons/faEllipsisVertical";
import { faLock } from "@fortawesome/sharp-solid-svg-icons/faLock";
import { faMicrochipAi } from "@fortawesome/sharp-solid-svg-icons/faMicrochipAi";
import { faPen } from "@fortawesome/sharp-solid-svg-icons/faPen";
import { faServer } from "@fortawesome/sharp-solid-svg-icons/faServer";
import { faShieldCheck } from "@fortawesome/sharp-solid-svg-icons/faShieldCheck";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { ErrorCallout } from "~/components/error-callout";
import { Elapsed } from "~/components/feedback";
import {
  Engine,
  ExternalTool,
  McpAccess,
  type SavedConnection,
} from "~/gen/dbselect/v1/connection_pb";
import { savedLetters } from "~/files/letters";
import { engineName } from "~/lib/engine";
import { selectedValue } from "~/lib/events";
import { markOf } from "~/lib/mark";
import { accessText } from "~/lib/mcp";

export type SavedAction = "read-only" | "edit" | "duplicate" | "delete";

/**
 * FILTER_FROM is how many saved connections a list of them holds before it gets a filter: the connect screen's cards,
 * and the AI clients page's levels.
 */
export const FILTER_FROM = 7;

/** describe is where a saved connection goes. A URL may embed credentials, so the server never lists one. */
export function describe(c: SavedConnection): string {
  if (c.source.case !== "fields") {
    return "connection URL";
  }
  const target = c.source.value.target;
  if (target.case === "file") {
    return target.value;
  }
  if (target.case === "files") {
    return target.value.files.map((f) => f.path).join(", ");
  }
  if (target.case === "server") {
    const server = target.value;
    if (c.engine === Engine.DYNAMODB) {
      const region = server.aws?.region || "the profile's region";
      const at = server.host ? `${region} at ${server.host}:${server.port}` : region;
      return server.username
        ? `${server.username}@${at}`
        : `${at} by profile ${server.aws?.profile || "default"}`;
    }
    const alias = server.oracle?.tnsAlias;
    const at = alias ? `${alias} (TNS alias)` : `${server.host}:${server.port}/${server.database}`;
    if (server.kerberos) {
      const principal = server.kerberos.principal;
      return `${at} by Kerberos${principal ? ` as ${principal}` : ""}`;
    }
    const user = server.username ? `${server.username}@` : "";
    const by = server.jwt
      ? " by JWT"
      : server.apiKey
        ? " by API key"
        : server.clientCertificate && !user
          ? " by certificate"
          : "";
    return user + at + by;
  }
  return "";
}

/**
 * SavedCard is one saved connection on the connect screen: what it is, where it goes, what is true of it, and
 * Connect. A colored one wears its color along its top edge and in its engine's block. While it connects it says so, counts the seconds, and can be cancelled; when it fails, the failure is
 * in the card, with the ways on from it.
 */
export function SavedCard({
  connection: c,
  connecting,
  disabled,
  error,
  readOnlyReason,
  onConnect,
  onCancel,
  onAction,
}: {
  connection: SavedConnection;
  connecting: boolean;
  disabled: boolean;
  /** error is why this card's last Connect failed. */
  error: unknown;
  /** readOnlyReason is why the connection cannot be opened as a read-only session, or empty. */
  readOnlyReason: string;
  onConnect: () => void;
  onCancel: () => void;
  onAction: (action: SavedAction) => void;
}) {
  return (
    <article
      className="connection-card panel"
      data-busy={connecting}
      aria-busy={connecting}
      {...markOf(c.color)}
    >
      <header className="connection-card-head">
        <span className="engine-mark engine-mark-l" aria-hidden="true">
          {savedLetters(c)}
        </span>
        <div className="connection-card-title">
          <h2 className="truncate">{c.name}</h2>
          <span className="eyebrow">{engineName(c.engine)}</span>
        </div>
        <wa-dropdown
          placement="bottom-end"
          onwa-select={(e) => onAction(selectedValue(e) as SavedAction)}
        >
          <wa-button slot="trigger" appearance="plain" size="s">
            <FontAwesomeIcon icon={faEllipsisVertical} />
            <span className="wa-visually-hidden">More for {c.name}</span>
          </wa-button>
          <wa-dropdown-item value="read-only" disabled={readOnlyReason !== "" || disabled}>
            <FontAwesomeIcon slot="icon" icon={faLock} fixedWidth />
            Connect read-only
            <span slot="details" className="text-quiet">
              {readOnlyReason || "this session refuses every write"}
            </span>
          </wa-dropdown-item>
          <wa-divider></wa-divider>
          <wa-dropdown-item value="edit">
            <FontAwesomeIcon slot="icon" icon={faPen} fixedWidth />
            Edit
          </wa-dropdown-item>
          <wa-dropdown-item value="duplicate">
            <FontAwesomeIcon slot="icon" icon={faCopy} fixedWidth />
            Duplicate
          </wa-dropdown-item>
          <wa-dropdown-item value="delete" variant="danger">
            <FontAwesomeIcon slot="icon" icon={faTrash} fixedWidth />
            Delete
          </wa-dropdown-item>
        </wa-dropdown>
      </header>
      <p className="connection-card-target mono" title={describe(c)}>
        {describe(c)}
      </p>
      <div className="connection-card-chips">
        {c.importedFrom !== ExternalTool.UNSPECIFIED && (
          <span className="chip chip-highlight">needs password</span>
        )}
        {c.readOnly && (
          <span className="chip chip-warning">
            <FontAwesomeIcon icon={faLock} /> read-only
          </span>
        )}
        {c.confirmWrites && (
          <span className="chip">
            <FontAwesomeIcon icon={faShieldCheck} /> confirm writes
          </span>
        )}
        {c.ssh && c.ssh.host !== "" && (
          <span className="chip chip-brand">
            <FontAwesomeIcon icon={faServer} /> ssh {c.ssh.host}
          </span>
        )}
        {c.mcpAccess !== McpAccess.UNSPECIFIED && (
          <span className="chip">
            <FontAwesomeIcon icon={faMicrochipAi} /> AI {accessText[c.mcpAccess].toLowerCase()}
          </span>
        )}
      </div>
      {error !== undefined && error !== null && (
        <ErrorCallout title="Connection failed" error={error} onRetry={onConnect}>
          <wa-button size="s" appearance="plain" onClick={() => onAction("edit")}>
            Edit the connection
          </wa-button>
        </ErrorCallout>
      )}
      <footer className="connection-card-foot">
        {connecting ? (
          <>
            <span className="connection-card-wait" role="status">
              Connecting… <Elapsed />
            </span>
            <wa-button size="s" appearance="outlined" onClick={onCancel}>
              Cancel
            </wa-button>
          </>
        ) : (
          <wa-button variant="brand" className="cta" disabled={disabled} onClick={onConnect}>
            Connect
            <span slot="end">
              <FontAwesomeIcon icon={faArrowRight} />
            </span>
          </wa-button>
        )}
      </footer>
    </article>
  );
}
