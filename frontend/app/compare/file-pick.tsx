import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import { type ReactNode, useState } from "react";

import { desktop } from "~/lib/desktop";
import { own } from "~/lib/events";
import { PathField } from "~/tools/parts";
import type { SourceKind } from "./files";

/** FilePick asks for a file, and draws the dialog that asks where the shell has none of the OS's. */
export interface FilePick {
  ask: (kind: SourceKind) => void;
  dialog: ReactNode;
}

/**
 * useFilePick asks for a file of a kind: through the OS's own dialog, or by its path where a browser shows the
 * window, since the file is read again from its place each time. onPicked takes the path, and onEnd runs once the
 * dialog has gone, however it went. target is a file for the compare's target, and not its source.
 */
export function useFilePick(
  onPicked: (kind: SourceKind, path: string) => void,
  onEnd: () => void,
  target = false,
): FilePick {
  const [asked, setAsked] = useState<{ kind: SourceKind; round: number }>();
  const [open, setOpen] = useState(false);
  const [path, setPath] = useState("");
  const ask = (kind: SourceKind) => {
    const pick = desktop()?.pickFile;
    if (pick) {
      void pick(kind.pick)
        .then((picked) => picked && onPicked(kind, picked))
        .finally(onEnd);
      return;
    }
    setPath("");
    setAsked((last) => ({ kind, round: (last?.round ?? 0) + 1 }));
    setOpen(true);
  };
  const done = () => {
    setOpen(false);
    if (asked && path.trim() !== "") {
      onPicked(asked.kind, path.trim());
    }
  };
  return {
    ask,
    dialog: (
      <wa-dialog
        className="tool-dialog"
        label={
          target
            ? `A ${asked?.kind.noun ?? "file"} as the target`
            : `Compare with a ${asked?.kind.noun ?? "file"}`
        }
        open={open}
        light-dismiss
        onwa-after-hide={own(() => {
          setOpen(false);
          onEnd();
        })}
      >
        {asked && (
          <form
            key={asked.round}
            className="tool-form"
            onSubmit={(e) => {
              e.preventDefault();
              done();
            }}
          >
            <PathField
              label={`${asked.kind.noun}'s path`}
              placeholder={`/home/you/schema${asked.kind.extensions[0]}`}
              value={path}
              hint="Its full path on the machine dbSelect runs on. Each compare reads it again."
              onChange={setPath}
            />
          </form>
        )}
        <wa-button slot="footer" appearance="plain" onClick={() => setOpen(false)}>
          Cancel
        </wa-button>
        <wa-button slot="footer" variant="brand" disabled={path.trim() === ""} onClick={done}>
          Compare
        </wa-button>
      </wa-dialog>
    ),
  };
}
