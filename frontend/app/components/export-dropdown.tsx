import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import { faDownload } from "@fortawesome/sharp-solid-svg-icons/faDownload";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";

import { Feature } from "~/gen/dbselect/report/v1/report_service_pb";
import { backdrops } from "~/lib/backdrop";
import { selectedValue } from "~/lib/events";
import { countUsage } from "~/lib/reporting";

/** ExportDropdown is the Export button of a result, a table, or a chart: its items, and the value of the one chosen. */
export function ExportDropdown({
  onSelect,
  children,
}: {
  onSelect: (value: string) => void;
  children: ReactNode;
}) {
  return (
    <wa-dropdown
      className="export-dropdown"
      placement="bottom-end"
      onwa-select={(e) => {
        countUsage(Feature.EXPORTS);
        onSelect(selectedValue(e));
      }}
    >
      <wa-button slot="trigger" size="s" appearance="plain" with-caret>
        <FontAwesomeIcon icon={faDownload} />
        <span className="export-label">Export</span>
      </wa-button>
      {children}
    </wa-dropdown>
  );
}

/**
 * PictureItems are Export's items for a picture, one a way it is made, each with a submenu of the backdrops, whose
 * value is the way and the backdrop: "copy:dark".
 */
export function PictureItems({ pictures }: { pictures: Record<string, string> }) {
  return (
    <>
      {Object.entries(pictures).map(([picture, name]) => (
        <wa-dropdown-item key={picture}>
          {name}
          {backdrops.map(({ backdrop, label }) => (
            <wa-dropdown-item key={backdrop} slot="submenu" value={`${picture}:${backdrop}`}>
              {label}
            </wa-dropdown-item>
          ))}
        </wa-dropdown-item>
      ))}
    </>
  );
}
