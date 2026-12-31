import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import type { PipelinePreview } from "~/gen/dbselect/v1/pipeline_pb";
import { countOf } from "~/lib/text";
import { saidOf, waitText, writeText, type Card, type State } from "./model";

/** Counting is a count of all that comes out of a stage: its figure once it is read. */
export interface Counting {
  busy: boolean;
  total?: bigint;
}

/** StageDocuments is what comes out of a stage, or why nothing is shown, and always where it came from. */
export function StageDocuments({
  card,
  index,
  state,
  earlier,
  collection,
  seconds,
  folded,
  counting,
  runToHere,
  onPreview,
  onStop,
  onCount,
  onWhole,
  onOpen,
}: {
  card: Card;
  index: number;
  state: State;
  /** earlier are the documents from before the text changed, shown until the new ones are read. */
  earlier: PipelinePreview | undefined;
  collection: string;
  seconds: number;
  /** folded puts the documents under a line that opens them, where a card has no room beside its text. */
  folded: boolean;
  counting: Counting | undefined;
  runToHere: ReactNode;
  onPreview: () => void;
  onStop: () => void;
  onCount: () => void;
  onWhole: () => void;
  onOpen: (preview: PipelinePreview, row: number) => void;
}) {
  const n = index + 1;
  const again = (label: string) => (
    <wa-button size="s" appearance="outlined" onClick={onPreview}>
      {label}
      <span className="wa-visually-hidden"> of stage {n}</span>
    </wa-button>
  );
  const rows = (preview: PipelinePreview, stale: boolean) => (
    <ol className="stage-docs" data-stale={stale}>
      {preview.documents.map((text, row) => (
        <li key={row}>
          <button type="button" className="mono" onClick={() => onOpen(preview, row)}>
            <span className="wa-visually-hidden">
              Document {row + 1} out of stage {n}:{" "}
            </span>
            {text.length > 400 ? text.slice(0, 400) : text}
          </button>
        </li>
      ))}
    </ol>
  );
  const documents = (preview: PipelinePreview, stale: boolean) => {
    const said = saidOf(preview, card, collection, counting?.total);
    return (
      <>
        <p className="stage-said">
          <span className={said.sample ? "chip chip-warning" : "chip chip-quiet"}>{said.chip}</span>{" "}
          {stale && <span className="chip">before your edit</span>} {said.line}{" "}
          {said.countable && !stale && (
            <wa-button size="s" appearance="plain" loading={counting?.busy} onClick={onCount}>
              Count
              <span className="wa-visually-hidden"> all that comes out of stage {n}</span>
            </wa-button>
          )}
          {said.widen && !stale && (
            <wa-button size="s" appearance="plain" onClick={onWhole}>
              Read the whole collection
            </wa-button>
          )}
        </p>
        {said.notes.map((note) => (
          <p key={note} className="stage-note text-quiet">
            <FontAwesomeIcon icon={faTriangleExclamation} /> {note}
          </p>
        ))}
        {preview.documents.length === 0 ? (
          <p className="stage-note">
            {index === 0 && !said.sample
              ? `${collection || "The source"} holds no document that comes out.`
              : "No document comes out of this stage."}
          </p>
        ) : folded ? (
          <details className="stage-fold">
            <summary>
              {countOf(preview.documents.length, "document")}
              <span className="wa-visually-hidden"> out of stage {n}</span>
            </summary>
            {rows(preview, stale)}
          </details>
        ) : (
          rows(preview, stale)
        )}
      </>
    );
  };
  const kept = earlier && documents(earlier, true);
  switch (state.is) {
    case "off":
      return (
        <p className="stage-note">
          Off: Run and the previews skip it. In the text it is a comment.
        </p>
      );
    case "writes":
      return (
        <>
          <p className="stage-said">
            <span className="chip chip-warning">writes</span> {writeText(card)}
          </p>
          <div className="stage-foot">{runToHere}</div>
        </>
      );
    case "unread":
      return (
        <p className="stage-note">
          {card.fault === undefined || card.operator !== ""
            ? "Nothing is read while this stage can't be."
            : "It can't be read, so nothing comes out of it."}
        </p>
      );
    case "idle":
      return (
        <div className="stage-foot">
          <span className="text-quiet">Not read yet.</span>
          {again("Preview")}
        </div>
      );
    case "stopped":
      return (
        <div className="stage-foot">
          <span className="text-quiet">Stopped. Nothing was read.</span>
          {again("Preview")}
        </div>
      );
    case "waits":
      return (
        <>
          <p className="stage-note text-quiet">{waitText(state.on, state.why)}</p>
          {state.why === "reading" && kept}
        </>
      );
    case "reading":
      return (
        <>
          <div className="stage-foot">
            <Busy>Reading stage {n}…</Busy>
            <wa-button size="s" appearance="plain" onClick={onStop}>
              Stop
              <span className="wa-visually-hidden"> reading stage {n}</span>
            </wa-button>
          </div>
          {kept}
        </>
      );
    case "timedOut":
      return (
        <>
          <p className="stage-note">
            The preview was stopped after {seconds} seconds. Run has no such limit.
          </p>
          <div className="stage-foot">
            {again("Preview again")}
            {runToHere}
          </div>
        </>
      );
    case "refused": {
      const at = state.preview.stage;
      return (
        <ErrorCallout
          title={`Stage ${at + 1} was refused`}
          error={new Error(state.preview.error?.message)}
          details={state.preview.error}
        >
          {again("Preview again")}
        </ErrorCallout>
      );
    }
    case "failed":
      return (
        <ErrorCallout title={`Stage ${n} was not read`} error={state.error} onRetry={onPreview} />
      );
    case "done":
      return (
        <>
          {documents(state.preview, false)}
          <div className="stage-foot">{runToHere}</div>
        </>
      );
  }
}
