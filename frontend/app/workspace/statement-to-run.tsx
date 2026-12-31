import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";

import { SqlText } from "~/table/sql-text";

/** StatementToRun is a statement for an administrator to run on the server, to copy: the app never runs it. */
export function StatementToRun({
  title,
  text,
  note,
}: {
  title: string;
  text: string;
  note?: string;
}) {
  return (
    <div className="statement-to-run">
      <div className="statement-panel-head">
        <span className="eyebrow">{title}</span>
        <wa-copy-button value={text} copy-label="Copy"></wa-copy-button>
      </div>
      <SqlText text={text} label={title} />
      <p className="form-note">dbSelect does not run this. {note}</p>
    </div>
  );
}
