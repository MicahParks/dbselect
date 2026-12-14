import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import "@awesome.me/webawesome-pro/dist/components/radio/radio.js";
import type WaRadioGroup from "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";

import { own } from "~/lib/events";
import { running, type Lifecycle } from "./lifecycle";
import { closeToolDialog, type DialogKind } from "./open";
import type { RunOf } from "./run";

/**
 * ToolDialog is the frame of the Dump, the Restore, and the Export all rows dialog. It stays mounted and shut
 * until it opens, and while its run goes neither Escape nor a click outside closes it: Cancel is the one way to
 * stop a run.
 */
export function ToolDialog({
  kind,
  open,
  label,
  danger,
  run,
  children,
}: {
  kind: DialogKind;
  open: boolean;
  label: string;
  /** danger draws the dialog as one for what cannot be taken back. */
  danger?: boolean;
  run: Lifecycle;
  children: ReactNode;
}) {
  const busy = running(run);
  return (
    <wa-dialog
      className={danger ? "tool-dialog danger-dialog" : "tool-dialog"}
      label={label}
      open={open}
      light-dismiss={!busy}
      onwa-hide={own((event) => {
        if (busy && open) {
          event.preventDefault();
        }
      })}
      onwa-after-hide={own(() => closeToolDialog(kind))}
    >
      {children}
    </wa-dialog>
  );
}

/**
 * RunFooter is the dialog's buttons at each point of a run: Cancel and the action before it, the way to stop it
 * while it goes, and after it Close, with the way back to the options where it did not finish. `why` says what
 * the action still waits for.
 */
export function RunFooter({
  kind,
  tool,
  action,
  icon,
  danger,
  why,
  onStart,
}: {
  kind: DialogKind;
  tool: Pick<RunOf<Lifecycle, never>, "run" | "cancel" | "reset">;
  action: string;
  icon: IconDefinition;
  danger?: boolean;
  why: string;
  onStart: () => void;
}) {
  const { run } = tool;
  const close = () => closeToolDialog(kind);
  if (run.phase === "idle") {
    return (
      <>
        {why !== "" && (
          <span slot="footer" className="tool-why">
            {why}
          </span>
        )}
        <wa-button slot="footer" appearance="plain" onClick={close}>
          Cancel
        </wa-button>
        <wa-button
          slot="footer"
          variant={danger ? "danger" : "brand"}
          disabled={why !== ""}
          onClick={onStart}
        >
          <span slot="start">
            <FontAwesomeIcon icon={icon} />
          </span>
          {action}
        </wa-button>
      </>
    );
  }
  if (running(run)) {
    return (
      <wa-button
        slot="footer"
        appearance="outlined"
        variant="danger"
        loading={run.phase === "cancelling"}
        onClick={tool.cancel}
      >
        Cancel the {kind}
      </wa-button>
    );
  }
  return (
    <>
      {run.phase !== "done" && (
        <wa-button slot="footer" appearance="plain" onClick={tool.reset}>
          Back to the options
        </wa-button>
      )}
      <wa-button slot="footer" variant={run.phase === "done" ? "brand" : "neutral"} onClick={close}>
        Close
      </wa-button>
    </>
  );
}

/** FormatField picks which file format a dump or an export is written in, or a restore reads. */
export function FormatField({
  formats,
  value,
  onChange,
}: {
  formats: { id: string; label: string; extension: string }[];
  value: string;
  onChange: (id: string) => void;
}) {
  return (
    <wa-radio-group
      className="tool-choice"
      label="Format"
      orientation="horizontal"
      value={value}
      onInput={(e) => onChange(String((e.target as WaRadioGroup).value ?? ""))}
    >
      {formats.map((f) => (
        <wa-radio key={f.id} appearance="button" value={f.id}>
          {f.label}
          <span className="tool-extension mono">{f.extension}</span>
        </wa-radio>
      ))}
    </wa-radio-group>
  );
}
