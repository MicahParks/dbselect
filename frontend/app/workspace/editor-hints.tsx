import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { useId } from "react";

import type { HelperStatus } from "~/editor/helpers";
import { useMedia } from "~/lib/media";

/** EditorHints say in the query toolbar what the editor shows at the cursor: a snippet's places, a missing WHERE. */
export function EditorHints({
  status,
  onNext,
  onDone,
}: {
  status: HelperStatus | undefined;
  onNext: () => void;
  onDone: () => void;
}) {
  const coarse = useMedia("(pointer: coarse)");
  const uid = useId();
  // A tooltip adds itself to what labels its anchor, which would hide the chip's own words were it all.
  return (
    <span className="editor-hints" role="status">
      {status?.places && (
        <>
          <span className={coarse ? "chip editor-hint-keys" : "chip"}>snippet</span>
          {coarse ? (
            <>
              <wa-button size="s" appearance="plain" onClick={onNext}>
                Next place
              </wa-button>
              <wa-button size="s" appearance="plain" onClick={onDone}>
                Done
              </wa-button>
            </>
          ) : (
            <span className="editor-hint-keys">Tab next place · Esc done</span>
          )}
        </>
      )}
      {status?.noWhere && (
        <>
          <button
            type="button"
            id={`${uid}no-where`}
            className="chip chip-warning editor-no-where"
            aria-labelledby={`${uid}no-where`}
          >
            no WHERE
          </button>
          <wa-tooltip for={`${uid}no-where`} trigger={coarse ? "click" : "hover focus"}>
            {status.noWhere}
          </wa-tooltip>
        </>
      )}
    </span>
  );
}
