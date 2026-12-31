import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { typed } from "~/lib/events";

/** SearchField is the text every column of a file is searched for. */
export function SearchField({
  value,
  disabled,
  onType,
  onSearch,
}: {
  value: string;
  disabled: boolean;
  onType: (text: string) => void;
  onSearch: () => void;
}) {
  return (
    <wa-input
      className="label-hidden file-search"
      type="search"
      size="s"
      label="Search every column"
      placeholder="Search every column"
      with-clear
      autocomplete="off"
      spellcheck={false}
      disabled={disabled}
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
