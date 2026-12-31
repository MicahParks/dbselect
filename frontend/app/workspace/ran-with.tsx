import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { Fragment, useId } from "react";

import { countOf } from "~/lib/text";
import { parameterOf, placeholder, valueText, type Parameters } from "./parameters";

const SHOWN = 24;
const EACH = 3;

/**
 * RanWith is what a result ran with, since the fields may hold other values by now: a chip for each parameter, or
 * where there are many or the bar is narrow, one that counts them. Each holds its whole value in its tooltip.
 */
export function RanWith({ names, values }: { names: string[]; values: Parameters }) {
  const uid = useId();
  if (names.length === 0) {
    return null;
  }
  const said = names.map((name) => ({ name, value: valueText(parameterOf(values, name)) }));
  return (
    <>
      {said.length <= EACH &&
        said.map(({ name, value }, i) => {
          const letters = [...value];
          return (
            <Fragment key={name}>
              <span
                id={`${uid}${i}`}
                className="chip chip-quiet chip-name mono ran-with-each"
                tabIndex={0}
              >
                {placeholder(name)}{" "}
                {letters.length > SHOWN ? `${letters.slice(0, SHOWN).join("")}…` : value}
              </span>
              <wa-tooltip for={`${uid}${i}`}>
                {placeholder(name)} was {value}
              </wa-tooltip>
            </Fragment>
          );
        })}
      <span
        id={`${uid}all`}
        className={`chip chip-quiet chip-name ran-with-all${said.length > EACH ? " ran-with-many" : ""}`}
        tabIndex={0}
      >
        {countOf(said.length, "parameter")}
      </span>
      <wa-tooltip for={`${uid}all`}>
        <span className="ran-with-list mono">
          {said.map(({ name, value }) => (
            <span key={name}>
              {placeholder(name)} {value}
            </span>
          ))}
        </span>
      </wa-tooltip>
    </>
  );
}

/** WithValues is, under a statement about to run, the values it is sent. */
export function WithValues({ names, values }: { names: string[]; values: Parameters }) {
  return (
    <span className="with-values mono text-quiet">
      with{" "}
      {names.map((name, i) => (
        <Fragment key={name}>
          {i > 0 && ", "}
          {placeholder(name)} = {valueText(parameterOf(values, name))}
        </Fragment>
      ))}
    </span>
  );
}
