import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faPen } from "@fortawesome/sharp-solid-svg-icons/faPen";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type FormEvent, type KeyboardEvent, useRef, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { type DebugVariable, DebugVariableScope } from "~/gen/dbselect/v1/debug_pb";
import { errorMessage } from "~/lib/api";
import { typed } from "~/lib/events";
import { formatCount } from "~/lib/text";
import { frameName, sentence, valueShown, valueText } from "./model";
import { debugs, type Live } from "./store";

const scopes: Partial<Record<DebugVariableScope, string>> = {
  [DebugVariableScope.ARGUMENT]: "Arguments",
  [DebugVariableScope.LOCAL]: "Locals",
  [DebugVariableScope.PACKAGE]: "Package",
  [DebugVariableScope.ROW]: "Row",
};

/** Line is one line of the variables' list: a variable, or what is said in its place among them. */
type Line =
  | { kind: "variable"; v: DebugVariable; depth: number; parent: string; told: boolean }
  | { kind: "scope"; key: string; label: string }
  | { kind: "wait" | "more" | "note" | "failed"; key: string; depth: number; path: string };

/** linesOf lays out a frame's variables as they are read so far, those opened in place under what holds them. */
function linesOf(live: Live, path = "", depth = 0, out: Line[] = []): Line[] {
  const listed = debugs.listedOf(live, path);
  if (!listed) {
    return out;
  }
  const several =
    depth === 0 && new Set(listed.variables.map((v) => v.scope)).size > 1 ? listed.variables : [];
  const names = new Map<string, number>();
  for (const v of listed.variables) {
    names.set(v.name, (names.get(v.name) ?? 0) + 1);
  }
  let scope: DebugVariableScope | undefined;
  for (const v of listed.variables) {
    if (several.length > 0 && v.scope !== scope) {
      scope = v.scope;
      out.push({ kind: "scope", key: `scope ${v.scope}`, label: scopes[v.scope] ?? "Others" });
    }
    out.push({ kind: "variable", v, depth, parent: path, told: (names.get(v.name) ?? 0) > 1 });
    if (v.expandable && debugs.isOpen(live, v)) {
      linesOf(live, v.path, depth + 1, out);
    }
  }
  const extra = (kind: "wait" | "more" | "note" | "failed") =>
    out.push({ kind, key: `${kind} ${path}`, depth, path });
  if (listed.status === "reading" && listed.variables.length === 0) {
    extra("wait");
  }
  if (listed.status === "failed") {
    extra("failed");
  }
  if (listed.next !== "") {
    extra("more");
  }
  if (listed.incomplete !== "") {
    extra("note");
  }
  return out;
}

/** Editing is a value being typed over a variable's. */
interface Editing {
  path: string;
  text: string;
  isNull: boolean;
  busy: boolean;
  error?: unknown;
}

/**
 * Variables are the variables of the frame shown, read at each stop: the one that just changed marked with what it
 * was, a record or a collection opened in place, and a value set in place as one literal.
 */
export function Variables({ live }: { live: Live }) {
  const { place } = live;
  const frame = live.frames.find((f) => f.index === live.frame);
  const grid = useRef<HTMLDivElement>(null);
  const [at, setAt] = useState("");
  const [editing, setEditing] = useState<Editing | null>(null);
  const [why, setWhy] = useState<{ path: string; says: string } | null>(null);
  const support = live.check.support;

  if (live.phase !== "paused") {
    return (
      <p className="stage-note debug-note">
        {live.phase === "returned"
          ? "It has returned: its variables are gone with its last frame."
          : "They are read again at its next stop."}
      </p>
    );
  }
  const unread =
    frame?.variablesUnreadable || (live.frame !== 0 && support?.callerVariablesUnsupported) || "";
  if (unread !== "") {
    return <p className="stage-note debug-note">{sentence(unread)}</p>;
  }
  const root = debugs.listedOf(live, "");
  if (!root || (root.status === "reading" && root.variables.length === 0)) {
    return (
      <div className="debug-note">
        <Busy>Reading the variables…</Busy>
      </div>
    );
  }
  if (root.status === "failed" && root.variables.length === 0) {
    return (
      <div className="debug-note">
        <ErrorCallout
          title="The variables could not be read"
          error={root.error}
          onRetry={() => debugs.again(place, "")}
        />
      </div>
    );
  }

  const lines = linesOf(live);
  const variables = lines.filter((l) => l.kind === "variable");
  const current = variables.some((l) => l.v.path === at) ? at : (variables[0]?.v.path ?? "");
  const focusRow = (path: string) => {
    setAt(path);
    requestAnimationFrame(() =>
      grid.current
        ?.querySelector<HTMLElement>(
          `[data-row="${variables.findIndex((l) => l.v.path === path)}"]`,
        )
        ?.focus(),
    );
  };
  const settable = (v: DebugVariable) => support?.setVariableUnsupported || v.unsettable || "";
  const edit = (v: DebugVariable) => {
    const reason = settable(v);
    if (reason !== "") {
      setEditing(null);
      setWhy({ path: v.path, says: `${v.name} takes no new value here: ${sentence(reason)}` });
      return;
    }
    setWhy(null);
    const text = valueText(v);
    setEditing({ path: v.path, text: text ?? "", isNull: text === null, busy: false });
  };
  const send = (v: DebugVariable) => {
    if (!editing || editing.busy) {
      return;
    }
    const value = editing.isNull ? { isNull: true } : { text: editing.text };
    setEditing({ ...editing, busy: true, error: undefined });
    debugs.setVariable(place, v, value).then(
      () => {
        setEditing(null);
        focusRow(v.path);
      },
      (error: unknown) => setEditing((now) => now && { ...now, busy: false, error }),
    );
  };
  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const row = event.target as HTMLElement;
    const index = Number(row.dataset.row ?? -1);
    const line = variables[index];
    if (!line || row.getAttribute("role") !== "row") {
      return;
    }
    const { v, parent } = line;
    const open = v.expandable && debugs.isOpen(live, v);
    const to = (i: number) => {
      const next = variables[Math.min(Math.max(i, 0), variables.length - 1)];
      if (next) {
        event.preventDefault();
        focusRow(next.v.path);
      }
    };
    switch (event.key) {
      case "ArrowDown":
        return to(index + 1);
      case "ArrowUp":
        return to(index - 1);
      case "Home":
        return to(0);
      case "End":
        return to(variables.length - 1);
      case "ArrowRight":
        event.preventDefault();
        return open ? to(index + 1) : v.expandable ? debugs.toggleOpen(place, v) : undefined;
      case "ArrowLeft":
        event.preventDefault();
        return open ? debugs.toggleOpen(place, v) : parent !== "" ? focusRow(parent) : undefined;
      case "Enter":
      case "F2":
        event.preventDefault();
        return edit(v);
    }
  };

  let row = -1;
  return (
    <div
      ref={grid}
      role="treegrid"
      aria-label={`Variables of ${frameName(frame)}`}
      className="debug-vars"
      onKeyDown={onKeyDown}
    >
      {variables.length === 0 && lines.length === 0 && (
        <p className="stage-note debug-note">This frame has no variables.</p>
      )}
      {lines.map((line) => {
        if (line.kind === "scope") {
          return (
            <div key={line.key} role="row" className="debug-var-scope">
              <span role="gridcell" aria-colspan={4} className="eyebrow">
                {line.label}
              </span>
            </div>
          );
        }
        const indent = { "--debug-depth": line.depth } as React.CSSProperties;
        if (line.kind !== "variable") {
          const listed = debugs.listedOf(live, line.path);
          return (
            <div key={line.key} role="row" className="debug-var-extra" style={indent}>
              <span role="gridcell" aria-colspan={4}>
                {line.kind === "wait" && <Busy timed={false}>Reading…</Busy>}
                {line.kind === "note" && (
                  <span className="text-quiet">{sentence(listed?.incomplete ?? "")}</span>
                )}
                {line.kind === "failed" && (
                  <span className="field-error">
                    Not read: {errorMessage(listed?.error)}{" "}
                    <button
                      type="button"
                      className="link-button"
                      onClick={() => debugs.again(place, line.path)}
                    >
                      Try again
                    </button>
                  </span>
                )}
                {line.kind === "more" && (
                  <wa-button
                    size="s"
                    appearance="plain"
                    loading={listed?.reading}
                    onClick={() => debugs.more(place, line.path)}
                  >
                    Show more
                  </wa-button>
                )}
              </span>
            </div>
          );
        }
        row += 1;
        const { v } = line;
        const open = v.expandable && debugs.isOpen(live, v);
        const was = debugs.was(place, live.frame, v);
        const text = valueText(v);
        const edited = editing?.path === v.path ? editing : null;
        const reason = settable(v);
        return (
          <div
            key={`v ${v.path}`}
            role="row"
            aria-level={line.depth + 1}
            aria-expanded={v.expandable ? open : undefined}
            tabIndex={v.path === current ? 0 : -1}
            data-row={row}
            data-changed={was ? "true" : undefined}
            className="debug-var"
            style={indent}
            onFocus={(e) => e.target === e.currentTarget && setAt(v.path)}
          >
            <span role="gridcell" className="debug-var-name">
              {v.expandable ? (
                <button
                  type="button"
                  tabIndex={-1}
                  className="debug-var-twist"
                  aria-label={`${open ? "Shut" : "Open"} ${v.name}`}
                  onClick={() => debugs.toggleOpen(place, v)}
                >
                  <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
                </button>
              ) : (
                <span className="debug-var-twist" />
              )}
              <span className="mono debug-var-word" title={v.path}>
                {v.name}
              </span>
              {line.told && v.declaredLine > 0 && (
                <span className="debug-var-line">line {v.declaredLine}</span>
              )}
            </span>
            <span role="gridcell" className="debug-var-value mono">
              {was && (
                <span key={live.stops} className="debug-var-mark">
                  <span className="wa-visually-hidden">changed: </span>
                </span>
              )}
              {v.unshown !== "" ? (
                <span className="text-quiet debug-var-words">not shown</span>
              ) : text === undefined ? (
                <span className="text-quiet debug-var-words">
                  {v.count > 0 ? `${formatCount(v.count)} elements` : ""}
                </span>
              ) : text === null ? (
                <span className="debug-var-null">NULL</span>
              ) : text === "" ? (
                <span className="text-quiet debug-var-words">empty</span>
              ) : (
                <span className="debug-var-text" title={text}>
                  {text}
                </span>
              )}
              {v.cut && (
                <span className="chip chip-quiet" title="Only the start of the value is read">
                  cut
                </span>
              )}
              {was && <span className="debug-var-was">was {valueShown(was.text)}</span>}
            </span>
            <span role="gridcell" className="debug-var-type mono" title={v.dataType}>
              {v.dataType}
            </span>
            <span role="gridcell" className="debug-var-actions">
              <button
                type="button"
                tabIndex={-1}
                className="debug-var-set"
                aria-label={`Set ${v.name}`}
                aria-disabled={reason !== ""}
                title={reason === "" ? "Set its value (Enter)" : sentence(reason)}
                onClick={() => edit(v)}
              >
                <FontAwesomeIcon icon={faPen} />
              </button>
            </span>
            {v.unshown !== "" && (
              <p role="gridcell" aria-colspan={3} className="debug-var-unshown">
                {sentence(v.unshown)}
              </p>
            )}
            {why?.path === v.path && (
              <p role="gridcell" aria-colspan={4} className="debug-var-why">
                {why.says}
              </p>
            )}
            {edited && (
              <SetValue
                name={v.name}
                editing={edited}
                onChange={(patch) => setEditing({ ...edited, ...patch })}
                onSet={() => send(v)}
                onCancel={() => {
                  setEditing(null);
                  focusRow(v.path);
                }}
              />
            )}
          </div>
        );
      })}
    </div>
  );
}

/** SetValue is the field a variable is given one value in: a literal as a result shows it, or NULL. */
function SetValue({
  name,
  editing,
  onChange,
  onSet,
  onCancel,
}: {
  name: string;
  editing: Editing;
  onChange: (patch: Partial<Editing>) => void;
  onSet: () => void;
  onCancel: () => void;
}) {
  const focus = (input: WaInput | null) => {
    void input?.updateComplete.then(() => {
      if (input.isConnected && document.activeElement?.closest(".debug-var-edit") === null) {
        input.focus();
        input.select();
      }
    });
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    onSet();
  };
  return (
    <form
      role="gridcell"
      aria-colspan={4}
      className="debug-var-edit"
      onSubmit={submit}
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.stopPropagation();
          onCancel();
        } else if (e.key === "Enter" && (e.target as Element).localName === "wa-input") {
          e.preventDefault();
          onSet();
        }
      }}
    >
      <wa-input
        ref={focus}
        size="s"
        className="mono-value label-hidden debug-var-field"
        label={`New value of ${name}`}
        placeholder={editing.isNull ? "NULL" : "A value, not an expression"}
        value={editing.isNull ? "" : editing.text}
        disabled={editing.isNull || editing.busy}
        onInput={(e) => onChange({ text: typed(e) })}
      ></wa-input>
      <wa-checkbox
        size="s"
        checked={editing.isNull}
        disabled={editing.busy}
        onInput={(e) => onChange({ isNull: (e.target as WaCheckbox).checked })}
      >
        NULL
      </wa-checkbox>
      <wa-button size="s" variant="brand" type="submit" loading={editing.busy}>
        Set
      </wa-button>
      <wa-button size="s" appearance="plain" disabled={editing.busy} onClick={onCancel}>
        Cancel
      </wa-button>
      {editing.error !== undefined && (
        <p className="field-error debug-var-refused" role="alert">
          Not set. {sentence(errorMessage(editing.error))}
        </p>
      )}
    </form>
  );
}

/**
 * Watches reads a variable by a path the customer types, now and at each stop after: a package's variable, a field, an
 * element. An engine that reads none so says why in the field's place.
 */
export function Watches({ live }: { live: Live }) {
  const [path, setPath] = useState("");
  const unsupported = live.check.support?.typedPathsUnsupported ?? "";
  const paused = live.phase === "paused";
  const add = (event: FormEvent) => {
    event.preventDefault();
    const typedPath = path.trim();
    if (typedPath !== "" && paused) {
      debugs.watch(live.place, typedPath);
      setPath("");
    }
  };
  return (
    <div className="debug-watches">
      {live.watches.length > 0 && (
        <ul className="debug-watch-list" aria-label="Read by path">
          {live.watches.map((w) => {
            const text = w.variable && valueText(w.variable);
            return (
              <li key={w.path} className="debug-watch">
                <span className="mono debug-var-word">{w.path}</span>
                <span className="mono debug-var-value">
                  {w.error !== undefined ? (
                    <span className="field-error">{sentence(errorMessage(w.error))}</span>
                  ) : !w.variable ? (
                    <span className="text-quiet">…</span>
                  ) : w.variable.unshown !== "" ? (
                    <span className="text-quiet">Not shown: {sentence(w.variable.unshown)}</span>
                  ) : text === null ? (
                    <span className="debug-var-null">NULL</span>
                  ) : (
                    <span className="debug-var-text" title={text}>
                      {text}
                    </span>
                  )}
                </span>
                <button
                  type="button"
                  className="debug-var-set"
                  aria-label={`Stop reading ${w.path}`}
                  title="Stop reading it"
                  onClick={() => debugs.unwatch(live.place, w.path)}
                >
                  <FontAwesomeIcon icon={faXmark} />
                </button>
              </li>
            );
          })}
        </ul>
      )}
      <form className="debug-watch-form" onSubmit={add}>
        <wa-input
          size="s"
          className="mono-value label-hidden"
          label="Path of a variable to read"
          placeholder="Read a variable by its path"
          value={path}
          disabled={unsupported !== "" || !paused}
          onInput={(e) => setPath(typed(e))}
        ></wa-input>
        <wa-button
          size="s"
          appearance="outlined"
          type="submit"
          disabled={unsupported !== "" || !paused || path.trim() === ""}
        >
          Read
        </wa-button>
      </form>
      {unsupported !== "" && <p className="field-hint">{sentence(unsupported)}</p>}
    </div>
  );
}
