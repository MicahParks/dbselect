import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { useState } from "react";
import { Link, useNavigate } from "react-router";

import { Capability, type Connection } from "~/gen/dbselect/v1/connection_pb";
import { can, engineName } from "~/lib/engine";
import { own } from "~/lib/events";
import { markOf } from "~/lib/mark";
import { label, rememberConnection, useSession } from "~/lib/session";
import { convertHref } from "~/workspace/store";

/**
 * TargetDialog picks the database a schema is converted into, from the source's side: the conversion's tab
 * lives in the workspace of what it writes, so this is where the way there starts.
 */
export function TargetDialog({
  open,
  source,
  schema,
  tables,
  onClose,
}: {
  open: boolean;
  source: Connection;
  schema: string;
  /** tables are the source's tables to check alone; every table where there is none. */
  tables?: string[];
  onClose: () => void;
}) {
  const navigate = useNavigate();
  const peers = (useSession().data?.connections ?? [source]).filter((c) =>
    can(c, Capability.CONVERT),
  );
  const [picked, setPicked] = useState("");
  const target = peers.find((c) => c.id === picked && !c.readOnly);
  const go = () => {
    if (!target) {
      return;
    }
    onClose();
    rememberConnection(target.id);
    void navigate(
      convertHref(target.id, {
        source: target.id === source.id ? "" : source.id,
        sourceSchema: schema,
        targetSchema: "",
      }),
      { state: tables ? { tables } : undefined, viewTransition: target.id !== source.id },
    );
  };
  return (
    <wa-dialog
      label={`Convert ${tables?.length === 1 ? tables[0] : schema} to another database`}
      className="confirm-dialog"
      open={open}
      light-dismiss
      onwa-after-hide={own(onClose)}
    >
      <div className="convert-pick">
        <wa-select
          label="Target"
          placeholder="Pick an open connection"
          value={picked}
          onInput={(e) => setPicked(String((e.target as WaSelect).value ?? ""))}
        >
          {peers.map((c) => (
            <wa-option key={c.id} value={c.id} label={label(c)} disabled={c.readOnly}>
              {c.color !== "" && (
                <span
                  slot="start"
                  className="mark-swatch"
                  aria-hidden="true"
                  {...markOf(c.color)}
                ></span>
              )}
              {label(c)}
              <span slot="end" className="text-quiet compare-database">
                {engineName(c.engine)} · {c.database}
                {c.readOnly && " · read-only"}
              </span>
            </wa-option>
          ))}
        </wa-select>
        <p className="stage-note">
          {label(source)} is only read. The tables are made in the target, in a tab of its
          workspace. <Link to="/connect">All connections…</Link>
        </p>
      </div>
      <wa-button slot="footer" appearance="plain" onClick={onClose}>
        Cancel
      </wa-button>
      <wa-button slot="footer" variant="brand" disabled={!target} onClick={go}>
        Continue
      </wa-button>
    </wa-dialog>
  );
}
