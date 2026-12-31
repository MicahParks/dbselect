import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { typed } from "~/lib/events";

/** SearchField is the text every column of a file is searched for. */
export function SearchField({
  label = "Search every column",
  value,
  disabled,
  why = "",
  onType,
  onSearch,
}: {
  label?: string;
  value: string;
  disabled: boolean;
  /** why is why it is disabled, where nothing else on the screen says so. */
  why?: string;
  onType: (text: string) => void;
  onSearch: () => void;
}) {
  return (
    <wa-input
      className="label-hidden file-search"
      type="search"
      size="s"
      label={label}
      placeholder={label}
      with-clear
      autocomplete="off"
      spellcheck={false}
      disabled={disabled}
      title={why || undefined}
      value={value}
      onInput={(e) => onType(typed(e))}
      onKeyDown={(e) => {
        if (e.key === "Enter") {
          e.preventDefault();
          onSearch();
        }
      }}
    >
      <span slot="start">
        <FontAwesomeIcon icon={faMagnifyingGlass} />
      </span>
    </wa-input>
  );
}
