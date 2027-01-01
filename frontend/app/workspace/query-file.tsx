import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faCircleInfo } from "@fortawesome/sharp-solid-svg-icons/faCircleInfo";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useState } from "react";
import { Link } from "react-router";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { FileState } from "~/gen/dbselect/v1/folder_pb";
import type { SavedQuery } from "~/gen/dbselect/v1/saved_query_pb";
import { fileName } from "~/lib/folder";
import type { QueryTab } from "./store";

const MARK = /^(?:<{7}|>{7}) /m;

/** firstMark is where Git's first conflict mark is in a text, or -1. */
export function firstMark(sql: string): number {
  return sql.search(MARK);
}

/** FileCallout says over a tab what is true of its file, without taking the focus. */
export function FileCallout({
  variant,
  children,
  actions,
}: {
  variant: "warning" | "danger" | "neutral";
  children: ReactNode;
  actions?: ReactNode;
}) {
  return (
    <div className="pane-alert" role="status">
      <wa-callout variant={variant} size="s">
        <span slot="icon">
          <FontAwesomeIcon icon={variant === "neutral" ? faCircleInfo : faTriangleExclamation} />
        </span>
        <div className="file-callout">
          <span>{children}</span>
          {actions && <span className="file-callout-actions">{actions}</span>}
        </div>
      </wa-callout>
    </div>
  );
}

/** ChangedOnDisk offers the ways on from a file that changed while its tab was edited. */
export function ChangedOnDisk({
  path,
  onKeep,
  onTake,
  onOpen,
}: {
  path: string;
  onKeep: () => void;
  onTake: () => void;
  /** onOpen shows the file's beside this one, where it can be. */
  onOpen?: () => void;
}) {
  const [taking, setTaking] = useState(false);
  return (
    <>
      <FileCallout
        variant="warning"
        actions={
          <>
            <wa-button size="s" appearance="outlined" onClick={onKeep}>
              Keep mine
            </wa-button>
            {onOpen && (
              <wa-button size="s" appearance="plain" onClick={onOpen}>
                Open the file's in a new tab
              </wa-button>
            )}
            <wa-button size="s" appearance="plain" onClick={() => setTaking(true)}>
              Take the file's
            </wa-button>
          </>
        }
      >
        <strong>{fileName(path)}</strong> changed on disk while you were editing it.
      </FileCallout>
      <ConfirmDialog
        open={taking}
        title="Discard your edits?"
        confirmLabel="Discard them"
        onConfirm={() => {
          setTaking(false);
          onTake();
        }}
        onCancel={() => setTaking(false)}
      >
        <p style={{ margin: 0 }}>This tab takes what {fileName(path)} holds now.</p>
      </ConfirmDialog>
    </>
  );
}

/** OverwriteDialog asks before a file that changed since it was read is written over. */
export function OverwriteDialog({
  path,
  open,
  busy,
  onConfirm,
  onCancel,
}: {
  path: string;
  open: boolean;
  busy: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  return (
    <ConfirmDialog
      open={open}
      title={`Overwrite ${fileName(path)}?`}
      confirmLabel="Overwrite"
      busy={busy}
      onConfirm={onConfirm}
      onCancel={onCancel}
    >
      <p style={{ margin: 0 }}>
        It changed on disk after you opened it. Saving replaces what is there now.
      </p>
    </ConfirmDialog>
  );
}

/** QueryFileNotice is what stands over the editor of a query kept as a file, while there is something to say. */
export function QueryFileNotice({
  tab,
  linked,
  changed,
  onKeep,
  onTake,
  onOpen,
  onReveal,
  onDismissLost,
}: {
  tab: QueryTab;
  linked: SavedQuery | undefined;
  /** changed is a file that changed on disk while this tab was edited. */
  changed: boolean;
  onKeep: () => void;
  onTake: () => void;
  onOpen: () => void;
  onReveal: (at: number) => void;
  onDismissLost: () => void;
}) {
  if (tab.lost !== undefined) {
    return (
      <FileCallout
        variant="neutral"
        actions={
          <wa-button size="s" appearance="plain" onClick={onDismissLost}>
            Dismiss
          </wa-button>
        }
      >
        <strong>{fileName(tab.lost)}</strong> is no longer in the folder. Save keeps this text as a
        new file.
      </FileCallout>
    );
  }
  const file = linked?.file;
  if (!file) {
    return null;
  }
  if (changed) {
    return <ChangedOnDisk path={file.path} onKeep={onKeep} onTake={onTake} onOpen={onOpen} />;
  }
  const mark = firstMark(tab.sql);
  switch (file.state) {
    case FileState.CONFLICT:
      return (
        <FileCallout
          variant="danger"
          actions={
            mark >= 0 && (
              <wa-button size="s" appearance="outlined" onClick={() => onReveal(mark)}>
                Go to the first mark
              </wa-button>
            )
          }
        >
          This file has Git's conflict marks. Choose the lines to keep, here or in your editor, then
          save.
        </FileCallout>
      );
    case FileState.BROKEN:
      return (
        <FileCallout variant="warning">
          This file's head could not be read, so its whole text is here and it is offered on every
          connection. {file.problem} Mend it here or in your editor, then save.
        </FileCallout>
      );
    case FileState.NEWER:
      return (
        <FileCallout variant="neutral">
          A newer dbSelect wrote this file. It opens and runs here, and cannot be saved: this
          version could drop what it does not know.
        </FileCallout>
      );
    case FileState.UNREAD:
      return <FileCallout variant="warning">This file was not read. {file.problem}</FileCallout>;
    default:
      return file.kind !== "" && file.connections.length === 0 ? (
        <FileCallout variant="neutral">
          This query is for the kind <span className="mono">{file.kind}</span>, which no connection
          here has. <Link to="/settings/folder">Settings, Folder</Link> can give one that kind.
        </FileCallout>
      ) : null;
  }
}
