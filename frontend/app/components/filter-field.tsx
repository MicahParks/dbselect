import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { typed } from "~/lib/events";

/** FilterField is a bar's filter: a search field named for assistive technology, its placeholder for the eye. */
export function FilterField({
  ref,
  label,
  placeholder,
  className = "",
  value,
  onChange,
  onKeyDown,
}: {
  ref?: (field: WaInput | null) => void;
  label: string;
  placeholder: string;
  className?: string;
  value: string;
  onChange: (value: string) => void;
  onKeyDown?: (event: KeyboardEvent) => void;
}) {
  return (
    <wa-input
      ref={ref}
      size="s"
      label={label}
      className={`label-hidden ${className}`}
      placeholder={placeholder}
      type="search"
      with-clear
      value={value}
      onInput={(e) => onChange(typed(e))}
      onKeyDown={onKeyDown}
    >
      <span slot="start">
        <FontAwesomeIcon icon={faMagnifyingGlass} />
      </span>
    </wa-input>
  );
}
