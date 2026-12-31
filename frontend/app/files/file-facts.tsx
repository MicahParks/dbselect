import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import type { OpenFile } from "~/gen/dbselect/v1/files_pb";
import { formatBytes, formatCount } from "~/lib/text";
import { layoutWords, malformed } from "./model";

/**
 * FileFacts are how a table's file is read, a chip for each part, its size, and how many of its rows are malformed.
 * In a narrow pane how it is read is one chip.
 */
export function FileFacts({
  file,
  onReadAs,
  onProblems,
}: {
  file: OpenFile;
  onReadAs: () => void;
  onProblems: () => void;
}) {
  const words = file.file?.csv ? layoutWords(file.file.csv) : [];
  const bad = malformed(file);
  return (
    <div className="file-facts">
      <button type="button" className="chip chip-menu file-facts-short" onClick={onReadAs}>
        {words.slice(0, 3).join(" · ")}
      </button>
      {words.map((word) => (
        <span key={word} className="chip file-facts-long">
          {word}
        </span>
      ))}
      <wa-button className="file-facts-long" size="s" appearance="plain" onClick={onReadAs}>
        Read as…
      </wa-button>
      {file.changed !== "" && (
        <span className="chip chip-warning">
          <FontAwesomeIcon icon={faTriangleExclamation} /> from before the change
        </span>
      )}
      {bad > 0n && (
        <button type="button" className="chip chip-warning chip-menu" onClick={onProblems}>
          <FontAwesomeIcon icon={faTriangleExclamation} /> {formatCount(bad)}
          {file.done ? "" : "+"} {bad === 1n ? "row" : "rows"} malformed
        </button>
      )}
      <span className="file-facts-long text-quiet">{formatBytes(file.size)}</span>
    </div>
  );
}
