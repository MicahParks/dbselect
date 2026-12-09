import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/drawer/drawer.js";
import { faIndent } from "@fortawesome/sharp-solid-svg-icons/faIndent";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, type RefObject, useRef, useState } from "react";

import { notify } from "~/components/toast";
import { canFormat } from "~/editor/format";
import { SqlEditor, type SqlEditorHandle } from "~/editor/sql-editor";
import { own } from "~/lib/events";
import { useWorkspace } from "~/workspace/context";

/** SqlTarget is what a SQL drawer edits: its title, the text it starts from, and what saving it does. */
export interface SqlTarget {
  label: string;
  text: string;
  /** hint says what the text is and what Apply does with it. */
  hint: ReactNode;
  saveLabel: string;
  onSave: (text: string) => void;
}

/**
 * SqlDrawer edits SQL the schema editor stages, a view's query or a trigger's statement, in the connection's own
 * dialect. Saving stages it; Apply runs it.
 */
export function SqlDrawer({ target, onClose }: { target: SqlTarget | null; onClose: () => void }) {
  const editor = useRef<SqlEditorHandle>(null);
  return (
    <wa-drawer
      label={target?.label ?? ""}
      placement="end"
      open={target !== null}
      onwa-after-show={own(() => editor.current?.focus())}
      onwa-after-hide={own(onClose)}
      className="sql-drawer"
    >
      {target && (
        <Body key={target.label + target.text} target={target} editor={editor} onClose={onClose} />
      )}
    </wa-drawer>
  );
}

function Body({
  target,
  editor,
  onClose,
}: {
  target: SqlTarget;
  editor: RefObject<SqlEditorHandle | null>;
  onClose: () => void;
}) {
  const { traits } = useWorkspace();
  const [text, setText] = useState(target.text);
  const formatDialect = traits?.formatDialect ?? "";
  const formats = canFormat(formatDialect);
  const format = () => {
    if (!formats) {
      notify("There is no formatter for this database's SQL.", "warning");
      return;
    }
    try {
      editor.current?.format();
    } catch (error) {
      notify(error instanceof Error ? error.message : String(error), "danger", 6000);
    }
  };
  const ready = text.trim() !== "";
  const save = () => {
    if (ready) {
      target.onSave(text.trim());
      onClose();
    }
  };
  return (
    <>
      <div className="sql-drawer-body">
        <p className="sql-drawer-hint">{target.hint}</p>
        <div className="sql-drawer-editor">
          <SqlEditor
            ref={editor}
            dialect={traits?.editorDialect ?? ""}
            formatDialect={formatDialect}
            value={target.text}
            onChange={setText}
            onRun={save}
            onSave={save}
            onFormat={format}
            autoFocus
          />
        </div>
        <div className="sql-drawer-keys">
          <span>
            <kbd>Ctrl</kbd> <kbd>Enter</kbd> stages it
          </span>
          <span>Nothing runs until Apply.</span>
          {formats && (
            <wa-button size="s" appearance="plain" onClick={format}>
              <span slot="start">
                <FontAwesomeIcon icon={faIndent} />
              </span>
              Format
            </wa-button>
          )}
        </div>
      </div>
      <wa-button slot="footer" appearance="plain" onClick={onClose}>
        Cancel
      </wa-button>
      <wa-button slot="footer" variant="brand" disabled={!ready} onClick={save}>
        {target.saveLabel}
      </wa-button>
    </>
  );
}
