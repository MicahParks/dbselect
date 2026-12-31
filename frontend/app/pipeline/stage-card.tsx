import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faArrowDown } from "@fortawesome/sharp-solid-svg-icons/faArrowDown";
import { faArrowUp } from "@fortawesome/sharp-solid-svg-icons/faArrowUp";
import { faCopy } from "@fortawesome/sharp-solid-svg-icons/faCopy";
import { faDiagramSubtask } from "@fortawesome/sharp-solid-svg-icons/faDiagramSubtask";
import { faEllipsisVertical } from "@fortawesome/sharp-solid-svg-icons/faEllipsisVertical";
import { faGripDotsVertical } from "@fortawesome/sharp-solid-svg-icons/faGripDotsVertical";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId, useRef, type DragEvent, type ReactNode, type Ref } from "react";

import { StageEditor, type StageEditorHandle, type TypedStage } from "~/editor/stage-editor";
import type { MongoCatalog } from "~/editor/mongodb";
import { selectedValue } from "~/lib/events";
import { nameOf, type Card } from "./model";

/** StageAct is what a card's menu, its grip, and its switch ask for. */
export type StageAct =
  | { is: "off"; off: boolean }
  | { is: "move"; to: number }
  | { is: "add"; at: number }
  | { is: "duplicate" | "remove" | "run" | "explain" };

/** Drop is where a stage that is dragged would land beside a card. */
export type Drop = "before" | "after" | undefined;

export function StageCard({
  ref,
  card,
  index,
  count,
  text,
  before,
  catalog,
  message,
  held,
  explains,
  dragging,
  drop,
  documents,
  onAct,
  onDrag,
  onOver,
  onDrop,
  onChange,
  onCursor,
  onUndo,
  onRedo,
  onRun,
  onSave,
}: {
  ref?: Ref<StageEditorHandle>;
  card: Card;
  index: number;
  count: number;
  /** text is the card's own part of the query's text. */
  text: string;
  before: string;
  catalog: MongoCatalog;
  /** message is why the card's text cannot be read, empty when it can. */
  message: string;
  /** held is why the stages cannot be changed now, empty when they can. */
  held: string;
  explains: boolean;
  dragging: boolean;
  drop: Drop;
  /** documents is what comes out of the stage, undefined where that is not shown. */
  documents: ReactNode;
  onAct: (act: StageAct) => void;
  onDrag: (dragging: boolean) => void;
  /** onOver and onDrop answer whether what is dragged is a stage: anything else is the editor's. */
  onOver: (drop: "before" | "after") => boolean;
  onDrop: (drop: "before" | "after") => boolean;
  onChange: (typed: TypedStage) => void;
  onCursor: (at: number) => void;
  onUndo: () => void;
  onRedo: () => void;
  onRun: (all: boolean) => void;
  onSave: () => void;
}) {
  const uid = useId();
  const item = useRef<HTMLLIElement>(null);
  const n = index + 1;
  const name = nameOf(card);
  const none = card.operator === "" && message === "";
  const sideOf = (event: DragEvent) => {
    const box = item.current!.getBoundingClientRect();
    return event.clientY < box.top + box.height / 2 ? "before" : "after";
  };
  const cannotRun = card.off || message !== "" || held !== "" || none;
  return (
    <li
      ref={item}
      className="stage-card panel"
      aria-label={`Stage ${n}, ${name}`}
      data-stage={card.id}
      data-off={card.off}
      data-dragging={dragging}
      data-drop={drop}
      onDragOverCapture={(event) => {
        if (onOver(sideOf(event))) {
          event.preventDefault();
          event.stopPropagation();
          event.dataTransfer.dropEffect = "move";
        }
      }}
      onDropCapture={(event) => {
        if (onDrop(sideOf(event))) {
          event.preventDefault();
          event.stopPropagation();
        }
      }}
    >
      <div className="stage-head">
        {/* No button element: a browser starts no drag from one. */}
        <span
          role="button"
          tabIndex={0}
          className="tile-grip stage-grip"
          draggable={held === ""}
          aria-disabled={held !== ""}
          aria-label={`Move stage ${n}, ${name}`}
          title={held || "Drag, or Alt+Up and Alt+Down"}
          onDragStart={(event) => {
            event.dataTransfer.effectAllowed = "move";
            event.dataTransfer.setData("text/plain", name);
            if (item.current) {
              event.dataTransfer.setDragImage(item.current, 16, 16);
            }
            onDrag(true);
          }}
          onDragEnd={() => onDrag(false)}
          onKeyDown={(event) => {
            const by = event.key === "ArrowUp" ? -1 : event.key === "ArrowDown" ? 1 : 0;
            if (event.altKey && by !== 0) {
              event.preventDefault();
              if (held === "" && index + by >= 0 && index + by < count) {
                onAct({ is: "move", to: index + by });
              }
            }
          }}
        >
          <FontAwesomeIcon icon={faGripDotsVertical} />
        </span>
        <span className="stage-number text-quiet">{n}</span>
        <span className="stage-name mono">{card.operator || "…"}</span>
        <span className="stage-chips">
          {card.off && <span className="chip">off</span>}
          {card.writes && <span className="chip chip-warning">writes</span>}
          {message !== "" && <span className="chip chip-danger">can’t be read</span>}
          {none && <span className="chip chip-danger">not a stage</span>}
        </span>
        <wa-switch
          size="s"
          checked={!card.off}
          disabled={held !== "" || none}
          onInput={(e) => onAct({ is: "off", off: !(e.target as WaSwitch).checked })}
        >
          On
          <span className="wa-visually-hidden">
            , stage {n} {name}
          </span>
        </wa-switch>
        <wa-dropdown
          placement="bottom-end"
          onwa-select={(e) => {
            const value = selectedValue(e);
            if (value === "up" || value === "down") {
              onAct({ is: "move", to: index + (value === "up" ? -1 : 1) });
            } else if (value === "above" || value === "below") {
              onAct({ is: "add", at: index + (value === "above" ? 0 : 1) });
            } else {
              onAct({ is: value as "duplicate" | "remove" | "run" | "explain" });
            }
          }}
        >
          <wa-button slot="trigger" size="s" appearance="plain">
            <FontAwesomeIcon icon={faEllipsisVertical} />
            <span className="wa-visually-hidden">More for stage {n}</span>
          </wa-button>
          <wa-dropdown-item value="run" disabled={cannotRun}>
            <FontAwesomeIcon slot="icon" icon={faPlay} fixedWidth />
            Run to here
          </wa-dropdown-item>
          {explains && (
            <wa-dropdown-item value="explain" disabled={cannotRun}>
              <FontAwesomeIcon slot="icon" icon={faDiagramSubtask} fixedWidth />
              Explain to here
            </wa-dropdown-item>
          )}
          <wa-divider></wa-divider>
          <wa-dropdown-item value="above" disabled={held !== ""}>
            <FontAwesomeIcon slot="icon" icon={faPlus} fixedWidth />
            Add a stage above
          </wa-dropdown-item>
          <wa-dropdown-item value="below" disabled={held !== ""}>
            <FontAwesomeIcon slot="icon" icon={faPlus} fixedWidth />
            Add a stage below
          </wa-dropdown-item>
          <wa-dropdown-item value="duplicate" disabled={held !== "" || none}>
            <FontAwesomeIcon slot="icon" icon={faCopy} fixedWidth />
            Duplicate, turned off
          </wa-dropdown-item>
          <wa-divider></wa-divider>
          <wa-dropdown-item value="up" disabled={held !== "" || index === 0}>
            <FontAwesomeIcon slot="icon" icon={faArrowUp} fixedWidth />
            Move up
          </wa-dropdown-item>
          <wa-dropdown-item value="down" disabled={held !== "" || index === count - 1}>
            <FontAwesomeIcon slot="icon" icon={faArrowDown} fixedWidth />
            Move down
          </wa-dropdown-item>
          <wa-divider></wa-divider>
          <wa-dropdown-item
            value="remove"
            variant="danger"
            disabled={held !== "" && message === ""}
          >
            <FontAwesomeIcon slot="icon" icon={faXmark} fixedWidth />
            Remove
          </wa-dropdown-item>
        </wa-dropdown>
      </div>
      <div className="stage-text">
        <StageEditor
          ref={ref}
          value={text}
          label={`Stage ${n}, ${name}`}
          invalid={message !== ""}
          describedBy={message === "" ? undefined : `${uid}fault`}
          readOnly={card.off}
          catalog={catalog}
          before={before}
          onChange={onChange}
          onCursor={onCursor}
          onUndo={onUndo}
          onRedo={onRedo}
          onRun={onRun}
          onSave={onSave}
        />
        {message !== "" && (
          <p id={`${uid}fault`} className="field-error" role="alert">
            {message}
          </p>
        )}
      </div>
      {documents !== undefined && (
        <section className="stage-out" aria-label={`Documents out of stage ${n}`}>
          <h3 className="eyebrow">Documents out</h3>
          <div className="stage-out-body">{documents}</div>
        </section>
      )}
    </li>
  );
}
