import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import type { OpenFile } from "~/gen/dbselect/v1/files_pb";
import { formatBytes, formatCount } from "~/lib/text";
import { deletedText, malformed, malformedText, readWords, unsureOf } from "./model";

/**
 * FileFacts are how a table's file is read, a chip for each part, its size, and how many of its rows are malformed.
 * In a narrow pane how it is read is one button, of the parts that fit.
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
  const words = readWords(file);
  const deleted = deletedText(file);
  const short = [...words.slice(0, 3), ...(deleted === "" ? [] : [deleted])];
  const bad = malformed(file);
  return (
    <div className="file-facts">
      <button
        type="button"
        className="file-facts-short"
        title={short.join(" · ")}
        onClick={onReadAs}
      >
        {short.map((word, i) => (
          <span key={word} className="chip chip-menu">
            {i > 0 && <span className="wa-visually-hidden"> · </span>}
            {word}
          </span>
        ))}
      </button>
      {words.map((word) => (
        <span key={word} className="chip file-facts-long">
          {word}
        </span>
      ))}
      <wa-button className="file-facts-long" size="s" appearance="plain" onClick={onReadAs}>
        Read as…
      </wa-button>
      {deleted !== "" && (
        <button type="button" className="chip chip-menu file-facts-long" onClick={onReadAs}>
          {deleted}
        </button>
      )}
      {unsureOf(file).map(({ text, rest }) => (
        <button
          key={text}
          type="button"
          className="chip chip-warning chip-menu"
          title={text + (rest ?? "")}
          onClick={onReadAs}
        >
          <FontAwesomeIcon icon={faTriangleExclamation} /> {text}
          {rest && <span className="file-facts-long">{rest}</span>}
        </button>
      ))}
      {file.changed !== "" && (
        <span className="chip chip-warning">
          <FontAwesomeIcon icon={faTriangleExclamation} /> from before the change
        </span>
      )}
      {bad > 0n && (
        <button
          type="button"
          className="chip chip-warning chip-menu file-facts-bad"
          onClick={onProblems}
        >
          <FontAwesomeIcon icon={faTriangleExclamation} /> {formatCount(bad)}
          {file.done ? "" : "+"} {malformedText(file)}
        </button>
      )}
      <span className="file-facts-long text-quiet">{formatBytes(file.size)}</span>
    </div>
  );
}
