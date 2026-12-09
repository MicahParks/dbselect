import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { type ReactNode, useId } from "react";

import { autofocus } from "~/lib/autofocus";
import { typed } from "~/lib/events";

/** Suggest offers values for a field that is typed, as chips under it: a press writes one into the field. */
export function Suggest({
  label,
  words,
  pressed,
  disabled,
  onPick,
}: {
  /** label says what the chips are, before them and to assistive technology. */
  label: string;
  words: readonly string[];
  /** pressed marks the words the field already holds, where a press takes one out again. */
  pressed?: string[];
  disabled?: boolean;
  onPick: (word: string) => void;
}) {
  if (words.length === 0) {
    return null;
  }
  return (
    <div className="suggest" role="group" aria-label={label}>
      <span className="suggest-label">{label}</span>
      {words.map((word) => (
        <button
          key={word}
          type="button"
          className="suggest-chip"
          aria-pressed={pressed ? pressed.includes(word) : undefined}
          disabled={disabled}
          onClick={() => onPick(word)}
        >
          {word}
        </button>
      ))}
    </div>
  );
}

/** names reads a list of names as it is typed: in order, separated by commas. */
export function names(text: string): string[] {
  return text
    .split(",")
    .map((name) => name.trim())
    .filter((name) => name !== "");
}

/** toggled is a typed list with a name added at its end, or taken out where the list holds it. */
function toggled(text: string, name: string): string {
  const list = names(text);
  return (list.includes(name) ? list.filter((other) => other !== name) : [...list, name]).join(
    ", ",
  );
}

/**
 * NamesField is a list of column names typed in order, with the columns there are to pick from under it, and
 * under those what is wrong with it.
 */
export function NamesField({
  label,
  hint,
  value,
  columns,
  suggest,
  error,
  autoFocus,
  onChange,
}: {
  label: string;
  hint: string;
  value: string;
  /** columns are what the chips offer. */
  columns: string[];
  /** suggest says what the chips are. */
  suggest: string;
  /** error is what is wrong with the list, or nothing. */
  error: string;
  autoFocus?: boolean;
  onChange: (value: string) => void;
}) {
  return (
    <div className="field">
      <wa-input
        label={label}
        className="mono-value"
        hint={hint}
        value={value}
        ref={autoFocus ? autofocus : undefined}
        onInput={(e) => onChange(typed(e))}
      ></wa-input>
      {error !== "" && <p className="field-error">{error}</p>}
      <Suggest
        label={suggest}
        words={columns}
        pressed={names(value)}
        onPick={(name) => onChange(toggled(value, name))}
      />
    </div>
  );
}

/**
 * StageForm is a staging form in its dialog or drawer: one column of fields, and in the footer Cancel and the button
 * that submits it. noValidate, the default, leaves the browser's checks off: a form says what is wrong under each
 * field.
 */
export function StageForm({
  label,
  noValidate = true,
  onSubmit,
  onClose,
  children,
}: {
  /** label names the submit button. */
  label: string;
  noValidate?: boolean;
  onSubmit: () => void;
  onClose: () => void;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <>
      <form
        id={id}
        className="stage-form"
        noValidate={noValidate}
        onSubmit={(event) => {
          event.preventDefault();
          onSubmit();
        }}
      >
        {children}
      </form>
      <wa-button slot="footer" appearance="plain" onClick={onClose}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        onClick={() => (document.getElementById(id) as HTMLFormElement | null)?.requestSubmit()}
      >
        {label}
      </wa-button>
    </>
  );
}
