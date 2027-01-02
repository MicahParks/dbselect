import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import { faFileLines } from "@fortawesome/sharp-solid-svg-icons/faFileLines";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useState } from "react";

import { type Command, useCommands } from "~/components/palette";
import { ErrorCallout } from "~/components/error-callout";
import { fileName } from "~/files/model";
import type { AccessFile } from "~/gen/dbselect/v1/access_pb";
import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import { own } from "~/lib/events";
import { countOf, formatBytes, listOf } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { isAccess, left, useAccessFile } from "./model";
import { useReopenAccess } from "./open";

/** AccessChip is an Access database in the top bar: the Access that made it, and the way to what was not read of it. */
export function AccessChip() {
  const { connection } = useWorkspace();
  const file = useAccessFile(connection);
  return isAccess(connection) && file ? <About file={file} /> : null;
}

function About({ file }: { file: AccessFile }) {
  const [open, setOpen] = useState(false);
  useCommands((): Command[] => [
    {
      id: "ws:access",
      group: "This connection",
      label: "About this file",
      detail: file.version,
      icon: faFileLines,
      keywords: "access mdb accdb linked tables queries forms reports version",
      run: () => setOpen(true),
    },
  ]);
  const name = fileName(file.path);
  const kinds = left(file);
  return (
    <>
      <button type="button" className="chip chip-button dump-chip" onClick={() => setOpen(true)}>
        {file.problems.length > 0 && <FontAwesomeIcon icon={faTriangleExclamation} />}{" "}
        <span className="chip-long">{file.version}</span>
        <span className="chip-short">
          {file.version
            .replace(/^Access /, "")
            .replace(" to ", "–")
            .replace(" or later", "+")}
        </span>
      </button>
      <wa-dialog
        label={`About ${name}`}
        className="access-about"
        open={open}
        light-dismiss
        onwa-after-hide={own(() => setOpen(false))}
        style={{ "--width": "40rem" }}
      >
        {/* Nothing in it takes the focus, which is what scrolls it by the keyboard. */}
        <div className="wa-stack wa-gap-m" role="group" aria-label="What it holds" tabIndex={0}>
          <p>
            {file.version}, {formatBytes(file.size)}
            {file.encryption !== "" && `, encrypted with ${file.encryption}`}.{" "}
            {countOf(file.tables, "table")} and {countOf(file.relationships, "relationship")}.
            dbSelect opens it read-only and never writes to it, or beside it.
          </p>
          {file.problems.length > 0 && (
            <section>
              <h2 className="wa-heading-m">Not read</h2>
              <ul>
                {file.problems.map((problem) => (
                  <li key={problem}>{problem}</li>
                ))}
              </ul>
            </section>
          )}
          {file.linked.length > 0 && (
            <section>
              <h2 className="wa-heading-m">Linked tables</h2>
              <p>
                Their rows are in other files or databases, which dbSelect does not open from here.
              </p>
              <ul>
                {file.linked.map((l) => (
                  <li key={l.name}>
                    <span className="mono">{l.name}</span> is{" "}
                    <span className="mono">{l.source}</span> in{" "}
                    <span className="mono">{l.where}</span>
                  </li>
                ))}
              </ul>
            </section>
          )}
          {(file.queries > 0 || file.hiddenQueries > 0) && (
            <section>
              <h2 className="wa-heading-m">Saved queries</h2>
              <p>
                {file.queries > 0 &&
                  `${countOf(file.queries, "query", "queries")}, each shown as its text: Access's SQL is not run here. `}
                {file.hiddenQueries > 0 &&
                  `${countOf(file.hiddenQueries, "more is", "more are")} behind the forms and reports, and not shown.`}
              </p>
            </section>
          )}
          {kinds.length > 0 && (
            <section>
              <h2 className="wa-heading-m">Only Access opens these</h2>
              <p>{listOf(kinds)}. dbSelect counts them and reads nothing of them.</p>
            </section>
          )}
          <section>
            <h2 className="wa-heading-m">Queries you write here</h2>
            <p>
              They are SQLite's SQL, which dbSelect runs over the file. Text compares by its case,
              where Access takes A and a for the same: write COLLATE NOCASE to compare as Access
              does.
            </p>
          </section>
        </div>
        <wa-button slot="footer" variant="brand" data-dialog="close">
          Close
        </wa-button>
      </wa-dialog>
    </>
  );
}

/** AccessNotice says over every tab that the file is no longer the one opened, or that someone has it open in Access. */
export function AccessNotice() {
  const { connection } = useWorkspace();
  const file = useAccessFile(connection);
  const [seen, setSeen] = useState("");
  if (!file) {
    return null;
  }
  if (file.changed !== "") {
    return <Changed connection={connection} file={file} />;
  }
  if (file.lockFile === "" || file.lockFile === seen) {
    return null;
  }
  return (
    <wa-callout variant="neutral" className="file-notice" role="status">
      <div className="file-notice-body">
        <p>
          <strong>{fileName(file.path)} is open in Access</strong>, or was when Access last stopped:{" "}
          {fileName(file.lockFile)} is beside it. What is saved there is not read until the file is
          opened again.
        </p>
        <wa-button size="s" appearance="outlined" onClick={() => setSeen(file.lockFile)}>
          Dismiss
        </wa-button>
      </div>
    </wa-callout>
  );
}

function Changed({ connection, file }: { connection: Connection; file: AccessFile }) {
  const reopen = useReopenAccess();
  const run = useMutation({ mutationFn: () => reopen(connection) });
  return (
    <wa-callout variant="warning" className="file-notice" role="status">
      <span slot="icon">
        <FontAwesomeIcon icon={faTriangleExclamation} />
      </span>
      <div className="file-notice-body">
        <p>
          <strong>{fileName(file.path)}</strong> {file.changed}. The rows shown are from before, and
          nothing more is read from them.
        </p>
        <wa-button size="s" variant="brand" loading={run.isPending} onClick={() => run.mutate()}>
          Open it again
        </wa-button>
      </div>
      {run.error && (
        <ErrorCallout title={`${fileName(file.path)} was not opened`} error={run.error} />
      )}
    </wa-callout>
  );
}
