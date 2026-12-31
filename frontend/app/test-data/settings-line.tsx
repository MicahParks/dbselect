import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { useState } from "react";

import {
  TestDataKind,
  TestDataParents,
  TestDataSettings,
  TestDataSpread,
  type TestDataColumn,
  type TestDataTable,
} from "~/gen/dbselect/v1/test_data_pb";
import { typed } from "~/lib/events";
import { CountField } from "./count-field";
import { choicesOf, choicesText, type Generator } from "./model";

/** LAST_DAYS is how long a range that counts back from today is until it is told otherwise. */
const LAST_DAYS = 90;

type Text = "value" | "from" | "to" | "start" | "step" | "pattern";

/** Pick picks one of a few, its label before it. */
function Pick({
  label,
  value,
  placeholder,
  options,
  onPick,
}: {
  label: string;
  value: string;
  placeholder?: string;
  options: readonly { value: string; label: string }[];
  onPick: (value: string) => void;
}) {
  return (
    <wa-select
      // The select keeps the label of the option it first showed.
      key={`${value} ${options.length}`}
      size="s"
      className="inline-label gen-pick"
      label={label}
      placeholder={placeholder}
      value={value}
      onInput={(e) => {
        const next = String((e.target as WaSelect).value ?? "");
        if (next !== "" && next !== value) {
          onPick(next);
        }
      }}
    >
      {options.map((option) => (
        <wa-option key={option.value} value={option.value}>
          {option.label}
        </wa-option>
      ))}
    </wa-select>
  );
}

const SPREADS = [
  { value: String(TestDataSpread.EVEN), label: "Even" },
  { value: String(TestDataSpread.SKEWED), label: "Skewed: a few values come up often" },
];

const PARENTS = [
  { value: String(TestDataParents.NEW), label: "New rows" },
  { value: String(TestDataParents.HELD), label: "Rows already there" },
  { value: String(TestDataParents.BOTH), label: "Both" },
];

/** Choices is a list of values, one a line. It keeps what was typed, which a list read back would lose. */
function Choices({
  choices,
  onChange,
}: {
  choices: Generator["choices"];
  onChange: (choices: Generator["choices"]) => void;
}) {
  const [text, setText] = useState(() => choicesText(choices));
  return (
    <wa-textarea
      size="s"
      label="Values"
      className="mono-value gen-choices"
      rows={4}
      resize="vertical"
      hint="One a line. A number after a comma weighs it: gold, 5"
      autocomplete="off"
      spellcheck={false}
      value={text}
      onInput={(e) => {
        setText(typed(e));
        onChange(choicesOf(typed(e)));
      }}
    ></wa-textarea>
  );
}

/**
 * SettingsLine is what a column's generator may be told, under the column's own line: only the fields its kind of
 * generator reads. What is wrong with one is said under them.
 */
export function SettingsLine({
  id,
  column,
  settings,
  generator,
  start,
  today,
  tables,
  onChange,
}: {
  id: string;
  column: TestDataColumn;
  settings: TestDataSettings;
  /** generator is the column's, each setting as it was chosen or as the plan has it. */
  generator: Generator;
  /** start is where the plan goes on from, where a sequence is given none. */
  start: string;
  today: string;
  /** tables are those a value may be picked from. */
  tables: readonly TestDataTable[];
  onChange: (change: Partial<Generator>) => void;
}) {
  const wrong = column.problem?.setting ?? "";
  const field = (name: Text, label: string, hint?: string, placeholder?: string) => (
    <wa-input
      key={name}
      size="s"
      label={label}
      className="mono-value inline-label gen-field"
      autocomplete="off"
      spellcheck={false}
      hint={hint}
      placeholder={placeholder}
      value={generator[name] ?? ""}
      onInput={(e) => onChange({ [name]: typed(e) })}
    ></wa-input>
  );
  const spread = (
    <Pick
      label="Spread"
      value={String(generator.spread || TestDataSpread.EVEN)}
      options={SPREADS}
      onPick={(value) => onChange({ spread: Number(value) })}
    />
  );
  const ends = (
    <>
      {field("from", "From")}
      {field("to", "To")}
      {spread}
    </>
  );
  const fields = () => {
    switch (settings) {
      case TestDataSettings.VALUE:
        return field("value", "Value");
      case TestDataSettings.CHOICES:
        return (
          <Choices choices={generator.choices} onChange={(choices) => onChange({ choices })} />
        );
      case TestDataSettings.NUMBERS:
        return ends;
      case TestDataSettings.DATES: {
        const last = (generator.lastDays ?? 0) > 0;
        // A time of day has no days to count back.
        const clock =
          column.kind === TestDataKind.TIME ||
          /^\d\d?:/.test(generator.from ?? "") ||
          /^\d\d?:/.test(generator.to ?? "");
        if (clock) {
          return ends;
        }
        return (
          <>
            <Pick
              label="Range"
              value={last ? "last" : "between"}
              options={[
                { value: "last", label: `The last days before ${today}` },
                { value: "between", label: "From one day to another" },
              ]}
              onPick={(value) =>
                onChange(
                  value === "last"
                    ? { lastDays: LAST_DAYS, from: "", to: "" }
                    : { lastDays: 0, from: `${today.slice(0, 4)}-01-01`, to: today },
                )
              }
            />
            {last ? (
              <CountField
                label="Days"
                className="gen-short"
                value={generator.lastDays ?? LAST_DAYS}
                min={1}
                max={100_000}
                onCount={(lastDays) => onChange({ lastDays })}
              />
            ) : (
              <>
                {field("from", "From")}
                {field("to", "To")}
              </>
            )}
            {spread}
          </>
        );
      }
      case TestDataSettings.SEQUENCE:
        return (
          <>
            {field(
              "start",
              "Starts at",
              "Empty to go on from the highest value there.",
              start || undefined,
            )}
            {field("step", "Step")}
          </>
        );
      case TestDataSettings.PATTERN:
        return field("pattern", "Pattern", "A regular expression, such as [A-Z]{3}-[0-9]{4}");
      case TestDataSettings.WORDS:
        return (
          <>
            <CountField
              label="Words, from"
              className="gen-short"
              value={generator.minWords ?? 1}
              min={1}
              max={10_000}
              onCount={(minWords) => onChange({ minWords })}
            />
            <CountField
              label="to"
              of="words"
              className="gen-short"
              value={generator.maxWords ?? 1}
              min={1}
              max={10_000}
              onCount={(maxWords) => onChange({ maxWords })}
            />
          </>
        );
      case TestDataSettings.COLUMN: {
        const from = tables.find((t) => t.name === generator.table);
        const named = (names: readonly { name: string }[]) =>
          names.map((n, place) => ({ value: String(place), label: n.name }));
        const placed = (names: readonly { name: string }[], name: string | undefined) => {
          const place = names.findIndex((n) => n.name === name);
          return place < 0 ? "" : String(place);
        };
        const columns = from?.columns ?? [];
        return (
          <>
            <Pick
              label="Table"
              placeholder="Pick a table"
              value={placed(tables, generator.table)}
              options={named(tables)}
              onPick={(place) => onChange({ table: tables[Number(place)]!.name, column: "" })}
            />
            <Pick
              key={generator.table}
              label="Column"
              placeholder={from ? "Pick a column" : "Pick a table first"}
              value={placed(columns, generator.column)}
              options={named(columns)}
              onPick={(place) => onChange({ column: columns[Number(place)]!.name })}
            />
            <span className="stage-note">Picks from at most 10,000 of its values.</span>
          </>
        );
      }
      case TestDataSettings.PARENTS:
        return (
          <>
            <Pick
              label="Points at"
              value={String(generator.parents || TestDataParents.BOTH)}
              options={PARENTS}
              onPick={(value) => onChange({ parents: Number(value) })}
            />
            {spread}
          </>
        );
      default:
        return null;
    }
  };
  return (
    <div
      id={id}
      className="gen-settings enter"
      role="group"
      aria-label={`Settings of ${column.name}`}
    >
      {fields()}
      {wrong !== "" && <p className="field-error">{column.problem?.message}</p>}
    </div>
  );
}
