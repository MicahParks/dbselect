import "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaCombobox from "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";

import type { CreateOption } from "~/gen/dbselect/v1/table_change_pb";
import { own, typed } from "~/lib/events";
import {
  chosen,
  full,
  picked,
  shownOptions,
  type NamedColumn,
  type OptionInputs,
} from "./create-options";

type OptionInput = string | readonly number[];

/** setOptions says what the shown create options hold, for the fold that hides them: each one set, as words. */
function setOptions(
  options: readonly CreateOption[],
  inputs: OptionInputs,
  columns: readonly NamedColumn[],
): string[] {
  return shownOptions(options, inputs).flatMap((option) => {
    const held = inputs.get(option.id);
    const value =
      option.kind.case === "choice"
        ? typeof held === "string"
          ? (chosen(option, inputs)?.label ?? "")
          : ""
        : option.kind.case === "text"
          ? typeof held === "string"
            ? held.trim()
            : ""
          : picked(option, inputs, columns).join(", ");
    return value === "" ? [] : [`${option.label} ${value}`];
  });
}

/**
 * CreateFold is New table's create options, the engine's own, in a fold that says in chips what is set while it is
 * shut. columns are the dialog's, which a columns option picks from. generation is the dialog's opening: each
 * starts the fields afresh.
 */
export function CreateFold({
  options,
  inputs,
  columns,
  open,
  generation,
  onToggle,
  onChange,
}: {
  options: readonly CreateOption[];
  inputs: OptionInputs;
  columns: readonly NamedColumn[];
  open: boolean;
  generation: number;
  onToggle: (open: boolean) => void;
  onChange: (id: string, value: OptionInput) => void;
}) {
  const held = setOptions(options, inputs, columns);
  return (
    <wa-details
      className="create-fold"
      open={open}
      onwa-show={own(() => onToggle(true))}
      onwa-hide={own(() => onToggle(false))}
    >
      <span slot="summary" className="create-fold-summary">
        <span>Create options</span>
        <span className="create-fold-chips">
          {held.length === 0 ? (
            <span className="text-quiet form-note">the database's defaults</span>
          ) : (
            held.map((word) => (
              <span key={word} className="chip">
                {word}
              </span>
            ))
          )}
        </span>
      </span>
      <div key={generation} className="create-options">
        {shownOptions(options, inputs).map((option) => (
          <OptionField
            key={option.id}
            option={option}
            inputs={inputs}
            columns={columns}
            onChange={(value) => onChange(option.id, value)}
          />
        ))}
      </div>
    </wa-details>
  );
}

/**
 * OptionField is one of the engine's create options: a choice as a select, text as an input or, with suggestions, a
 * combobox that takes any text, and columns as a pick of the dialog's own, in order.
 */
function OptionField({
  option,
  inputs,
  columns,
  onChange,
}: {
  option: CreateOption;
  inputs: OptionInputs;
  columns: readonly NamedColumn[];
  onChange: (value: OptionInput) => void;
}) {
  const held = inputs.get(option.id);
  switch (option.kind.case) {
    case "choice":
      return (
        <wa-select
          label={option.label}
          hint={option.description}
          value={chosen(option, inputs)?.id ?? ""}
          onInput={(e) => onChange(String((e.target as WaSelect).value))}
        >
          {option.kind.value.choices.map((c) => (
            <wa-option key={c.id} value={c.id} label={c.label}>
              <span className="create-choice">
                {c.label}
                {c.description !== "" && (
                  <span className="create-choice-detail">{c.description}</span>
                )}
              </span>
            </wa-option>
          ))}
        </wa-select>
      );
    case "text": {
      const text = typeof held === "string" ? held : "";
      const { placeholder, suggestions } = option.kind.value;
      return suggestions.length > 0 ? (
        <wa-combobox
          label={option.label}
          hint={option.description}
          className="mono-value"
          placeholder={placeholder}
          allow-custom-value
          inputValue={text}
          onInput={(e) => onChange((e.target as WaCombobox).inputValue)}
        >
          {suggestions.map((suggestion, i) => (
            <wa-option key={suggestion} value={`s${i}`}>
              {suggestion}
            </wa-option>
          ))}
        </wa-combobox>
      ) : (
        <wa-input
          label={option.label}
          hint={option.description}
          className="mono-value"
          placeholder={placeholder}
          value={text}
          onInput={(e) => onChange(typed(e))}
        ></wa-input>
      );
    }
    case "columns": {
      const ids = Array.isArray(held) ? held : [];
      const most = option.kind.value.max;
      const atMost = most > 0 ? `At most ${most === 1 ? "one column" : `${most} columns`}.` : "";
      return (
        <wa-combobox
          label={option.label}
          hint={[option.description, atMost].filter(Boolean).join(" ")}
          placeholder="Pick the table's columns, in order"
          multiple
          with-clear
          max-options-visible={0}
          value={ids.map(String)}
          onInput={(e) => {
            const value = (e.target as WaCombobox).value;
            onChange(Array.isArray(value) ? value.map(Number) : []);
          }}
        >
          {columns
            .filter((c) => c.name.trim() !== "")
            .map((c) => (
              <wa-option
                key={c.id}
                value={String(c.id)}
                disabled={full(option, inputs) && !ids.includes(c.id)}
              >
                {c.name.trim()}
              </wa-option>
            ))}
        </wa-combobox>
      );
    }
  }
  return null;
}
