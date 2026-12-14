import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/color-picker/color-picker.js";
import type WaColorPicker from "@awesome.me/webawesome-pro/dist/components/color-picker/color-picker.js";
import { useId } from "react";

import { SWATCHES, colorText, validColor } from "~/lib/mark";

/**
 * ColorField is a connection's color: any color from the picker, which suggests six, or none. Beside the picker
 * it says the color in words, since a swatch alone names nothing.
 */
export function ColorField({
  color,
  onChange,
}: {
  /** color is "#rrggbb", or empty for none. */
  color: string;
  onChange: (color: string) => void;
}) {
  const id = useId();
  const picked = (event: Event) => {
    const value = (event.target as WaColorPicker).value ?? "";
    if (validColor(value)) {
      onChange(value.toLowerCase());
    }
  };
  return (
    <div className="color-field" role="group" aria-labelledby={`${id}label`}>
      <span id={`${id}label`} className="field-label">
        Color
      </span>
      <div className="color-field-row">
        <wa-color-picker
          label="Color"
          className="label-hidden"
          size="s"
          value={color}
          swatches={SWATCHES}
          without-format-toggle
          onInput={picked}
          onChange={picked}
        ></wa-color-picker>
        <span className="color-field-value mono" aria-live="polite">
          {color === "" ? "None" : colorText(color)}
        </span>
        <wa-button
          size="s"
          appearance="outlined"
          disabled={color === ""}
          onClick={() => onChange("")}
        >
          No color
        </wa-button>
      </div>
      <span className="color-field-hint">
        A band of the color runs across the top bar of the connection's window, and its card and its
        name among the open connections carry it. Red for production, say.
      </span>
    </div>
  );
}
