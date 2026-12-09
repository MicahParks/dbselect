import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import { faArrowUpRightFromSquare } from "@fortawesome/sharp-solid-svg-icons/faArrowUpRightFromSquare";
import { faCircleArrowUp } from "@fortawesome/sharp-solid-svg-icons/faCircleArrowUp";
import { faCircleInfo } from "@fortawesome/sharp-solid-svg-icons/faCircleInfo";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useSyncExternalStore } from "react";
import { Link } from "react-router";

import { type Command, useCommands } from "~/components/palette";
import type { Release } from "~/gen/dbselect/release/v1/release_pb";
import type { GetUpdateResponse } from "~/gen/dbselect/v1/update_service_pb";
import { autofocus } from "~/lib/autofocus";
import { own } from "~/lib/events";
import { listenerSet } from "~/lib/listeners";
import { useLicense } from "~/lib/license";
import {
  checkedWords,
  DOWNLOAD_URL,
  manager,
  offeredWords,
  renewalWords,
  useUpdate,
} from "~/lib/update";

// The one update dialog is the root's; the badge and the command palette open it from anywhere.
let dialogOpen = false;
const listeners = listenerSet();

function setDialogOpen(open: boolean) {
  dialogOpen = open;
  listeners.notify();
}

function openUpdateDialog() {
  setDialogOpen(true);
}

function closeUpdateDialog() {
  setDialogOpen(false);
}

/**
 * UpdateBadge sits before the license badge at the top of a screen while a newer version the license covers is
 * out. A compact window draws "Update" alone, and the badge keeps the version in its name.
 */
export function UpdateBadge() {
  const offered = useUpdate().data?.offered;
  if (!offered) return null;
  return (
    <button type="button" className="update-badge" onClick={openUpdateDialog}>
      <span>
        Update <span className="update-badge-version">{offered.version}</span>
      </span>
    </button>
  );
}

/**
 * UpdateDialog says which version is out and how this install takes it, mounted at the root and kept shut until
 * the badge opens it. dbSelect installs nothing itself: the dialog gives the way to the download page, or the
 * command of the package manager that updates this install.
 */
export function UpdateDialog() {
  const { data } = useUpdate();
  const open = useSyncExternalStore(listeners.subscribe, () => dialogOpen);
  const offered = data?.offered;
  useCommands((): Command[] =>
    offered
      ? [
          {
            id: "app:update",
            group: "dbSelect",
            label: `Update ${offered.version}`,
            detail: offeredWords(offered, undefined),
            icon: faCircleArrowUp,
            keywords: "upgrade new version release download install",
            run: openUpdateDialog,
          },
        ]
      : [],
  );
  return (
    <wa-dialog
      label={offered ? `dbSelect ${offered.version} is out` : "Update"}
      className="update-dialog"
      open={open && offered !== undefined}
      light-dismiss
      onwa-after-hide={own(closeUpdateDialog)}
    >
      {data && offered && <Offer update={data} offered={offered} />}
    </wa-dialog>
  );
}

/**
 * Offer is the dialog's content: the release and this build, how to update, a later release the key's updates do
 * not reach, and when the list was fetched. Download takes the first focus; a command leaves it to Close, since
 * a copy button's host cannot be given it.
 */
function Offer({ update, offered }: { update: GetUpdateResponse; offered: Release }) {
  const status = useLicense().data;
  const by = manager(update.method);
  return (
    <>
      <div className="dialog-body">
        <p>{offeredWords(offered, status)}</p>
        {by ? (
          <div className="tool-command">
            <div className="tool-command-head">
              <span>Update it with {by.name}:</span>
              <wa-copy-button value={by.command} copy-label="Copy the command"></wa-copy-button>
            </div>
            <pre className="tool-command-line">{by.command}</pre>
          </div>
        ) : (
          <div className="form-actions">
            <wa-button
              ref={autofocus}
              variant="brand"
              className="cta"
              href={DOWNLOAD_URL}
              target="_blank"
              rel="noopener"
            >
              Download
              <span slot="end">
                <FontAwesomeIcon icon={faArrowUpRightFromSquare} />
              </span>
            </wa-button>
          </div>
        )}
        {update.renewal && (
          <wa-callout variant="neutral">
            <span slot="icon">
              <FontAwesomeIcon icon={faCircleInfo} />
            </span>
            {renewalWords(update.renewal, status)}
          </wa-callout>
        )}
      </div>
      <p slot="footer" className="update-checked">
        <span>{checkedWords(update.checkTime)}</span>{" "}
        <span>
          <Link to="/settings/reporting" viewTransition onClick={closeUpdateDialog}>
            Settings, Privacy
          </Link>{" "}
          turns the check off.
        </span>
      </p>
      <wa-button
        ref={by ? autofocus : undefined}
        slot="footer"
        appearance="plain"
        onClick={closeUpdateDialog}
      >
        Close
      </wa-button>
    </>
  );
}
