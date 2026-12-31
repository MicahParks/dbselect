import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faLinkSlash } from "@fortawesome/sharp-solid-svg-icons/faLinkSlash";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";
import { useNavigate } from "react-router";

import { notify } from "~/components/toast";
import { ErrorCallout } from "~/components/error-callout";
import { EmptyState } from "~/components/feedback";
import { FileState, type FolderFile } from "~/gen/dbselect/v1/folder_pb";
import { useWorkspace } from "~/workspace/context";
import { hrefAfter, type Tab } from "~/workspace/store";

/**
 * GoneTab is a chart's or a dashboard's tab whose object could not be read, or is no longer there: why, and the
 * way to close the tab.
 */
export function GoneTab({
  noun,
  error,
  retrying,
  onRetry,
  close,
  children,
}: {
  noun: "chart" | "dashboard";
  error: unknown;
  retrying: boolean;
  onRetry: () => void;
  /** close closes the tab in the store and returns the tab to show in its place. */
  close: () => Tab | undefined;
  /** children say how an object comes to be gone. */
  children: ReactNode;
}) {
  const { connection } = useWorkspace();
  const navigate = useNavigate();
  const closeTab = () => {
    const next = close();
    void navigate(hrefAfter(connection.id, next), { replace: true });
  };
  return (
    <div className="tab-pane">
      <div className="pane-state">
        {error ? (
          <ErrorCallout
            title={`The ${noun} could not be opened`}
            error={error}
            onRetry={onRetry}
            retrying={retrying}
          >
            <wa-button size="s" appearance="plain" onClick={closeTab}>
              Close this tab
            </wa-button>
          </ErrorCallout>
        ) : (
          <EmptyState
            icon={faLinkSlash}
            title={`This ${noun} is gone`}
            actions={
              <wa-button appearance="outlined" onClick={closeTab}>
                Close this tab
              </wa-button>
            }
          >
            {children}
          </EmptyState>
        )}
      </div>
    </div>
  );
}

/** drawn reports what was read of a file: nothing is ever drawn from half of one. */
export function drawn(file: FolderFile | undefined, whole: boolean): boolean {
  return (
    file === undefined ||
    file.state === FileState.UNSPECIFIED ||
    (file.state === FileState.NEWER && whole)
  );
}

/** UnreadFile is a chart's or a dashboard's tab whose file cannot be read: why, and where it is. */
export function UnreadFile({
  noun,
  file,
  reading,
  onRead,
}: {
  noun: "chart" | "dashboard";
  file: FolderFile;
  reading: boolean;
  onRead: () => void;
}) {
  return (
    <div className="tab-pane">
      <div className="pane-state">
        <ErrorCallout
          title={`This ${noun}'s file cannot be read`}
          error={new Error(`${file.path}: ${file.problem}`)}
        >
          <p className="form-note">
            {file.state === FileState.NEWER
              ? "Update dbSelect to open it."
              : "Mend it in your editor. dbSelect leaves the file as it is."}
          </p>
          <wa-button size="s" appearance="outlined" loading={reading} onClick={onRead}>
            Read it again
          </wa-button>
          <wa-button
            size="s"
            appearance="plain"
            onClick={() =>
              void navigator.clipboard.writeText(file.path).then(
                () => notify("Copied the path"),
                () => notify("The path was not copied", "danger", 6000),
              )
            }
          >
            Copy path
          </wa-button>
        </ErrorCallout>
      </div>
    </div>
  );
}

/**
 * TitleHead opens a chart's or a dashboard's head: its icon, its title to edit, and a chip while what the tab
 * shows is not what is saved.
 */
export function TitleHead({
  icon,
  label,
  title,
  saved,
  changed,
  onTitle,
}: {
  icon: IconDefinition;
  /** label names the title's field, and stands in it while it is empty. */
  label: string;
  title: string;
  saved: boolean;
  changed: boolean;
  onTitle: (title: string) => void;
}) {
  return (
    <>
      <FontAwesomeIcon icon={icon} className="pane-icon" />
      <input
        className="title-input"
        type="text"
        aria-label={label}
        placeholder={label}
        spellCheck={false}
        value={title}
        onChange={(e) => onTitle(e.target.value)}
      />
      {!saved && <span className="chip chip-highlight">unsaved</span>}
      {saved && changed && <span className="chip chip-highlight">changed</span>}
    </>
  );
}
