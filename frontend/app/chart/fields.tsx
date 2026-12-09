import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";

import type { ChartType } from "~/gen/dbselect/v1/chart_pb";
import { typed } from "~/lib/events";
import { chartTypeText } from "./spec";

/** picked is a select's value as a list: its one value, or each of a multiple select's. */
export function picked(event: Event): string[] {
  return [(event.target as WaSelect).value ?? []].flat();
}

/** typedNumber is a number input's value, or undefined while it is empty or not a number. */
export function typedNumber(event: Event): number | undefined {
  const text = typed(event);
  const n = Number(text);
  return text.trim() === "" || !Number.isFinite(n) ? undefined : n;
}

/** NameOptions are a select's options of names, each its own value. */
export function NameOptions({ names }: { names: readonly string[] }) {
  return (
    <>
      {names.map((name) => (
        <wa-option key={name} value={name}>
          {name}
        </wa-option>
      ))}
    </>
  );
}

/** TypeOptions are a select's options of chart types, each by its number. */
export function TypeOptions({ types }: { types: readonly ChartType[] }) {
  return (
    <>
      {types.map((type) => (
        <wa-option key={type} value={String(type)}>
          {chartTypeText[type]}
        </wa-option>
      ))}
    </>
  );
}
