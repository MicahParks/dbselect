import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type { KeyboardEvent, ReactNode } from "react";

import { checkJson, errorText, formatJson } from "~/editor/json";
import { JsonEditor } from "~/editor/json-editor";
import { RoutineKind } from "~/gen/dbselect/v1/catalog_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import type { RoutineArgument, RoutineDetails } from "~/gen/dbselect/v1/routine_pb";
import { typed } from "~/lib/events";
import { SqlText } from "~/table/sql-text";
import { argumentMode, type Fill, fillError, takesValue } from "./call";

/** argumentLabel names an argument: its name, or its place where it has none. */
function argumentLabel(a: RoutineArgument, index: number): string {
  return a.name === "" ? `argument ${index + 1}` : a.name;
}

/** choicesOf are the values of a type that has few: a boolean's, an enum's. */
function choicesOf(a: RoutineArgument): string[] {
  return a.category === TypeCategory.BOOL ? ["true", "false"] : a.enumLabels;
}

/**
 * ArgumentForm is what a run gives a routine: each argument a value, NULL, or its default, then what the run may do
 * and the call it makes. checked says a run was asked for, so each field without a value says so.
 */
export function ArgumentForm({
  routine,
  fills,
  checked,
  base,
  may,
  call,
  notice,
  onFill,
  onRun,
}: {
  routine: RoutineDetails;
  fills: Fill[];
  checked: boolean;
  /** base begins the id of each argument's field, which its index ends. */
  base: string;
  /** may says what a run may do to the database. */
  may: ReactNode;
  call: string;
  notice?: ReactNode;
  onFill: (index: number, fill: Fill) => void;
  onRun: () => void;
}) {
  const onKeyDown = (event: KeyboardEvent<HTMLFormElement>) => {
    if (
      event.key === "Enter" &&
      !event.ctrlKey &&
      !event.metaKey &&
      (event.target as Element).localName === "wa-input"
    ) {
      event.preventDefault();
      onRun();
    }
  };
  return (
    <form
      className="routine-form"
      aria-label={`Arguments of ${routine.name}`}
      onSubmit={(e) => e.preventDefault()}
      onKeyDown={onKeyDown}
    >
      {notice}
      <p className="routine-returns mono">
        {routine.returnType !== "" && routine.kind !== RoutineKind.PROCEDURE
          ? `Returns ${routine.returnType}`
          : "Returns nothing but its outputs"}
      </p>
      {routine.arguments.length === 0 && <p className="stage-note">It takes no arguments.</p>}
      {routine.arguments.map((a, i) => (
        <ArgumentField
          key={i}
          id={`${base}${i}`}
          argument={a}
          label={argumentLabel(a, i)}
          fill={fills[i] ?? { mode: "value", value: "" }}
          checked={checked}
          onFill={(fill) => onFill(i, fill)}
        />
      ))}
      <p className="routine-may">{may}</p>
      <div className="routine-call">
        <div className="section-head">
          <h2 className="eyebrow">The call</h2>
          <div className="section-head-actions">
            <wa-copy-button value={call} copy-label="Copy the call"></wa-copy-button>
          </div>
        </div>
        <SqlText text={call} label="The call" className="routine-call-text" />
      </div>
    </form>
  );
}

function ArgumentField({
  id,
  argument: a,
  label,
  fill,
  checked,
  onFill,
}: {
  id: string;
  argument: RoutineArgument;
  label: string;
  fill: Fill;
  checked: boolean;
  onFill: (fill: Fill) => void;
}) {
  const mode = argumentMode(a);
  const head = (
    <span className="insert-field-head">
      <span className="insert-field-name mono">{label}</span>
      <span className="insert-field-type mono">{a.dataType}</span>
      {mode !== "" && <span className="chip">{mode}</span>}
    </span>
  );
  if (!takesValue(a) || a.unfillable !== "") {
    return (
      <div className="routine-field-fixed">
        {head}
        <span className="insert-field-note">
          {a.unfillable !== ""
            ? `Takes no value here: ${a.unfillable}.`
            : "Returned after the run."}
        </span>
      </div>
    );
  }
  const error = fillError(a, fill);
  const json = a.category === TypeCategory.JSON;
  const badJson = json && fill.mode === "value" && fill.value !== "" ? checkJson(fill.value) : null;
  const said =
    fill.mode === "null"
      ? "NULL"
      : fill.mode === "default"
        ? a.defaultValue || "the routine's own default"
        : "";
  return (
    <div className="insert-field routine-field" data-mode={fill.mode}>
      <wa-select
        className="insert-field-mode"
        size="s"
        value={fill.mode}
        onInput={(e) =>
          onFill({ ...fill, mode: String((e.target as WaSelect).value) as Fill["mode"] })
        }
      >
        <span slot="label">
          <span className="wa-visually-hidden">How </span>
          {head}
          <span className="wa-visually-hidden"> is given</span>
        </span>
        <wa-option value="value">Value</wa-option>
        <wa-option value="null">NULL</wa-option>
        {a.hasDefault && <wa-option value="default">Default</wa-option>}
      </wa-select>
      <div className="insert-field-fill">
        <div className="routine-field-fill">
          <ArgumentFill
            id={id}
            argument={a}
            label={`${label} value`}
            fill={fill}
            said={said}
            onFill={onFill}
          />
          {checked && error !== "" && <p className="field-error">{error}</p>}
          {badJson && <p className="field-error">{errorText(fill.value, badJson)}</p>}
          {fill.mode === "value" && fill.value === "" && a.category === TypeCategory.TEXT && (
            <p className="field-hint">Empty sends an empty string.</p>
          )}
        </div>
      </div>
    </div>
  );
}

function ArgumentFill({
  id,
  argument: a,
  label,
  fill,
  said,
  onFill,
}: {
  id: string;
  argument: RoutineArgument;
  label: string;
  fill: Fill;
  said: string;
  onFill: (fill: Fill) => void;
}) {
  const type = (value: string) => onFill({ mode: "value", value });
  const value = fill.mode === "value" ? fill.value : "";
  const choices = choicesOf(a);
  if (a.category === TypeCategory.JSON && fill.mode === "value") {
    return (
      <div className="insert-field-json" id={id}>
        <JsonEditor
          value={fill.value}
          onChange={type}
          onFormat={() => type(formatJson(fill.value, "format"))}
          wrap
          label={label}
          error={null}
        />
      </div>
    );
  }
  if (choices.length > 0) {
    return (
      <wa-select
        id={id}
        size="s"
        className="mono-value label-hidden"
        label={label}
        placeholder={said || "Pick a value"}
        value={value}
        onInput={(e) => type(String((e.target as WaSelect).value))}
      >
        {choices.map((choice) => (
          <wa-option key={choice} value={choice}>
            {choice}
          </wa-option>
        ))}
      </wa-select>
    );
  }
  return (
    <wa-input
      id={id}
      size="s"
      className="mono-value label-hidden"
      label={label}
      value={value}
      placeholder={said}
      onInput={(e) => type(typed(e))}
    ></wa-input>
  );
}
