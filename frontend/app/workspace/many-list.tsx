import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { type KeyboardEvent, useRef, useState } from "react";

import { Elapsed } from "~/components/feedback";
import { FilterField } from "~/components/filter-field";
import { markOf } from "~/lib/mark";
import { formatDuration } from "~/lib/text";
import { answerText, lacking, type Answer, type ManyColumn } from "./many";

/** Only is which databases of a run its list shows. */
export type Only = "all" | "failed" | "cut" | "differs";

const onlyText: Record<Only, string> = {
  all: "Failed only",
  failed: "Failed only",
  cut: "Cut short only",
  differs: "Other columns only",
};

/** differing are the answers without a column the others have. */
export function differing(answers: Answer[], columns: ManyColumn[]): Answer[] {
  const lacks = new Set(columns.flatMap((c) => c.lacks));
  return answers.filter((a) => lacks.has(a.name));
}

function shownOf(answers: Answer[], columns: ManyColumn[], only: Only): Answer[] {
  switch (only) {
    case "all":
      return answers;
    case "failed":
      return lacking(answers);
    case "cut":
      return answers.filter((a) => a.cut);
    case "differs":
      return differing(answers, columns);
  }
}

/**
 * ManyList is each database of a run and what came of it. Choosing one shows it alone; Escape, or choosing it again,
 * shows them all.
 */
export function ManyList({
  answers,
  columns,
  alone,
  only,
  onOnly,
  onAlone,
}: {
  answers: Answer[];
  columns: ManyColumn[];
  /** alone is the name of the one shown alone. */
  alone: string | undefined;
  only: Only;
  onOnly: (only: Only) => void;
  onAlone: (name: string | undefined) => void;
}) {
  const [needle, setNeedle] = useState("");
  const [at, setAt] = useState<string>();
  const list = useRef<HTMLUListElement>(null);
  const words = needle.trim().toLowerCase();
  const shown = shownOf(answers, columns, only).filter((a) => a.name.toLowerCase().includes(words));
  const stop = shown.find((a) => a.name === (at ?? alone)) ?? shown[0];
  const walk = (event: KeyboardEvent<HTMLUListElement>) => {
    const from = shown.findIndex((a) => a === stop);
    const to = {
      ArrowDown: from + 1,
      ArrowUp: from - 1,
      Home: 0,
      End: shown.length - 1,
    }[event.key];
    if (to !== undefined) {
      event.preventDefault();
      const next = shown[Math.min(Math.max(to, 0), shown.length - 1)];
      if (next) {
        setAt(next.name);
        const row = list.current?.children[shown.indexOf(next)];
        (row as HTMLElement | undefined)?.focus();
      }
    } else if ((event.key === "Enter" || event.key === " ") && stop) {
      event.preventDefault();
      onAlone(alone === stop.name ? undefined : stop.name);
    } else if (event.key === "Escape" && alone !== undefined) {
      event.preventDefault();
      event.stopPropagation();
      onAlone(undefined);
    }
  };
  return (
    <div className="many-list">
      <div className="many-list-head">
        <FilterField
          label="Filter the databases"
          placeholder="Filter…"
          value={needle}
          onChange={setNeedle}
        />
        <wa-switch
          size="s"
          checked={only !== "all"}
          onInput={(e) => onOnly((e.target as WaSwitch).checked ? "failed" : "all")}
        >
          {onlyText[only]}
        </wa-switch>
      </div>
      {shown.length === 0 && (
        <p className="many-list-none text-quiet">
          {words !== ""
            ? `No database matches “${needle.trim()}”.`
            : only === "failed"
              ? "None failed."
              : "None."}
        </p>
      )}
      <ul
        ref={list}
        role="listbox"
        aria-label="Databases"
        className="many-answers"
        hidden={shown.length === 0}
        onKeyDown={walk}
      >
        {shown.map((answer) => (
          <AnswerRow
            key={answer.name}
            answer={answer}
            lacks={columns.filter((c) => c.lacks.includes(answer.name)).map((c) => c.column.name)}
            alone={answer.name === alone}
            stop={answer === stop}
            onPick={() => {
              setAt(answer.name);
              onAlone(answer.name === alone ? undefined : answer.name);
            }}
          />
        ))}
      </ul>
    </div>
  );
}

const chips = {
  waiting: "chip chip-quiet",
  asking: "chip chip-quiet",
  running: "chip chip-brand",
  done: "chip chip-warning",
  failed: "chip chip-danger",
  "not-run": "chip chip-warning",
  cancelled: "chip chip-warning",
};

function AnswerRow({
  answer,
  lacks,
  alone,
  stop,
  onPick,
}: {
  answer: Answer;
  lacks: string[];
  alone: boolean;
  stop: boolean;
  onPick: () => void;
}) {
  const { name, color, state, cut, error } = answer;
  const said = answerText(answer, formatDuration);
  return (
    <li
      role="option"
      aria-selected={alone}
      tabIndex={stop ? 0 : -1}
      className="many-answer"
      data-state={state}
      onClick={onPick}
    >
      <span className="many-answer-name">
        <span className="mark-swatch" {...markOf(color)} aria-hidden="true"></span>
        <span className="truncate" title={name}>
          {name}
        </span>
      </span>
      <span className="many-answer-state">
        {state === "done" && !cut ? (
          <span className="mono text-quiet">{said}</span>
        ) : (
          <span className={chips[state]}>
            {state === "running" && <span className="live-dot" aria-hidden="true"></span>}
            {said}
          </span>
        )}
        {state === "running" && <Elapsed />}
        {lacks.length > 0 && (
          <span className="chip chip-warning chip-name" title={`It has no ${lacks.join(", ")}`}>
            no {lacks.join(", ")}
          </span>
        )}
      </span>
      {error?.message && (
        <span className="mono many-answer-error" title={error.message}>
          {error.message}
        </span>
      )}
    </li>
  );
}
