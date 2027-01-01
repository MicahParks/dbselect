import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";

import { autofocus } from "~/lib/autofocus";
import { own } from "~/lib/events";

/**
 * ConfirmDialog asks before something is done that cannot be taken back, or that needs a word first. A danger
 * one says so at its top and puts the keyboard on Cancel. While it works it is not asked twice, and Escape or a
 * click outside does not close it; its caller still can.
 */
export function ConfirmDialog({
  open,
  title,
  children,
  confirmLabel,
  cancelLabel = "Cancel",
  variant = "danger",
  busy,
  disabled,
  width,
  onConfirm,
  onCancel,
}: {
  open: boolean;
  title: string;
  children: ReactNode;
  confirmLabel: string;
  cancelLabel?: string;
  variant?: "danger" | "brand";
  busy?: boolean;
  /** disabled is a dialog with nothing in it to confirm yet. */
  disabled?: boolean;
  /** width overrides the dialog's --width custom property, e.g. "44rem". A narrow window still holds it. */
  width?: string;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const danger = variant === "danger";
  return (
    <wa-dialog
      label={title}
      className={danger ? "confirm-dialog confirm-danger" : "confirm-dialog"}
      open={open}
      light-dismiss
      onwa-hide={own((event) => {
        // The dialog asks before every close, its caller's too: `open` is still true only for the customer's.
        if (busy && open) event.preventDefault();
      })}
      onwa-after-hide={own(onCancel)}
      style={
        width ? { "--width": `min(${width}, calc(100vw - 2 * var(--wa-space-s)))` } : undefined
      }
    >
      {danger && (
        <span slot="label" className="confirm-title">
          <FontAwesomeIcon icon={faTriangleExclamation} />
          <span>{title}</span>
        </span>
      )}
      <div className="confirm-body">{children}</div>
      <wa-button
        slot="footer"
        ref={danger ? autofocus : undefined}
        appearance="plain"
        onClick={onCancel}
        disabled={busy}
      >
        {cancelLabel}
      </wa-button>
      <wa-button
        slot="footer"
        variant={variant}
        loading={busy}
        disabled={disabled}
        onClick={() => !busy && !disabled && onConfirm()}
      >
        {confirmLabel}
      </wa-button>
    </wa-dialog>
  );
}
