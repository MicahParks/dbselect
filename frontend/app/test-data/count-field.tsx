import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type { ReactNode } from "react";

import { typed } from "~/lib/events";

/**
 * CountField is a whole number in a row of fields. What is typed counts once it is a number in range: a field left
 * empty, or out of range, goes back to the number it had.
 */
export function CountField({
  id,
  label,
  of,
  value,
  min = 0,
  max = Number.MAX_SAFE_INTEGER,
  className,
  disabled,
  end,
  onCount,
}: {
  id?: string;
  label: string;
  /** of ends the label for assistive technology, where the eye has it from what the field stands in. */
  of?: string;
  value: number;
  min?: number;
  max?: number;
  className: string;
  disabled?: boolean;
  /** end is a unit after the number. */
  end?: ReactNode;
  onCount: (count: number) => void;
}) {
  const countOf = (text: string) => {
    const count = Number(text);
    return text.trim() !== "" && Number.isSafeInteger(count) && count >= min && count <= max
      ? count
      : undefined;
  };
  return (
    <wa-input
      id={id}
      type="number"
      inputmode="numeric"
      size="s"
      className={`inline-label ${className}`}
      autocomplete="off"
      without-spin-buttons
      min={min}
      max={max}
      disabled={disabled}
      value={String(value)}
      onInput={(e) => {
        const count = countOf(typed(e));
        if (count !== undefined && count !== value) {
          onCount(count);
        }
      }}
      onBlur={(e) => {
        const field = e.currentTarget as unknown as WaInput;
        if (countOf(field.value ?? "") === undefined) {
          field.value = String(value);
        }
      }}
    >
      <span slot="label">
        {label}
        {of && <span className="wa-visually-hidden"> {of}</span>}
      </span>
      {end && <span slot="end">{end}</span>}
    </wa-input>
  );
}
