import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import type { DataTable } from "~/gen/dbselect/v1/data_compare_pb";
import { typed } from "~/lib/events";
import { comparedColumns, NO_RULE, type Narrow, type Rule } from "./data-plan";
import { NameSelect } from "./pair-fold";

/**
 * Rules are how columns are compared where that is not value by value: how far apart two numbers or two dates still
 * are the same, and whether letter case and the white space at the ends count.
 */
export function Rules({
  table,
  narrow,
  ofFiles,
  onChange,
}: {
  table: DataTable;
  narrow: Narrow;
  /** ofFiles is a compare of two files, whose key's columns have rules too. */
  ofFiles: boolean;
  onChange: (rules: Narrow["rules"]) => void;
}) {
  const { rules } = narrow;
  const columns = comparedColumns(table)
    .map((c) => c.target)
    .filter((name) => ofFiles || !table.key.includes(name));
  const free = columns.filter((name) => rules[name] === undefined);
  return (
    <div className="pair-part">
      <h3 className="eyebrow">Compare as</h3>
      {Object.entries(rules).map(([name, rule]) => {
        if (!columns.includes(name)) {
          return null;
        }
        const set = (change: Partial<Rule>) =>
          onChange({ ...rules, [name]: { ...rule, ...change } });
        // A row is matched by its key as it is written, never by one near it.
        const near = !narrow.wholeRows && !table.key.includes(name);
        return (
          <div key={name} className="pair-rule" role="group" aria-label={`How ${name} is compared`}>
            <span className="pair-rule-name mono">{name}</span>
            {near && (
              <>
                <wa-input
                  size="s"
                  type="number"
                  label="Numbers equal within"
                  placeholder="0"
                  min={0}
                  step="any"
                  value={rule.numbers}
                  onInput={(e) => set({ numbers: typed(e) })}
                ></wa-input>
                <wa-input
                  size="s"
                  type="number"
                  label="Dates equal within (seconds)"
                  placeholder="0"
                  min={0}
                  step="any"
                  value={rule.seconds}
                  onInput={(e) => set({ seconds: typed(e) })}
                ></wa-input>
              </>
            )}
            <wa-switch
              size="s"
              checked={rule.ignoreCase}
              onInput={(e) => set({ ignoreCase: (e.target as WaSwitch).checked })}
            >
              Ignore letter case
            </wa-switch>
            <wa-switch
              size="s"
              checked={rule.trimSpace}
              onInput={(e) => set({ trimSpace: (e.target as WaSwitch).checked })}
            >
              Ignore white space at the ends
            </wa-switch>
            <wa-button
              size="s"
              appearance="plain"
              onClick={() =>
                onChange(Object.fromEntries(Object.entries(rules).filter(([of]) => of !== name)))
              }
            >
              <FontAwesomeIcon icon={faXmark} />
              <span className="wa-visually-hidden">Compare {name} as it is written</span>
            </wa-button>
          </div>
        );
      })}
      {free.length > 0 && (
        <NameSelect
          label="Add a column"
          placeholder="Pick one to compare otherwise"
          names={free}
          value=""
          onPick={(name) => onChange({ ...rules, [name]: NO_RULE })}
        />
      )}
      <p className="stage-note">
        {ofFiles
          ? "A column with no rule is the same where the two files have the same text for it."
          : "A column with no rule is the same where the target would keep the source's value as its own. A sync leaves what is the same as it is."}
      </p>
    </div>
  );
}
