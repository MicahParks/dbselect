import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import { faDownload } from "@fortawesome/sharp-solid-svg-icons/faDownload";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";

import { Feature } from "~/gen/dbselect/report/v1/report_service_pb";
import { errorMessage } from "~/lib/api";
import { type Backdrop, backdrops } from "~/lib/backdrop";
import { downloadFile } from "~/lib/download";
import { selectedValue } from "~/lib/events";
import { countUsage } from "~/lib/reporting";
import { notify } from "./toast";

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

/** drawingPictures are the ways a drawing is exported as a picture, as Export names them. */
export const drawingPictures = {
  png: "Download PNG",
  copy: "Copy image",
  svg: "Download SVG",
} as const;

/** A PictureChoice is one of a drawing's picture items: the way and the backdrop, "png:dark". */
export type PictureChoice = `${keyof typeof drawingPictures}:${Backdrop}`;

/** A Drawing is what Export makes pictures of: what it is called, its file's name, and how each picture is made. */
export interface Drawing {
  /** noun names the drawing in a toast: "diagram", "flame graph". */
  noun: string;
  /** file is the downloaded file's name, less its extension. */
  file: string;
  svg: (backdrop: Backdrop) => string | Promise<string>;
  png: (backdrop: Backdrop) => Promise<Blob>;
}

/**
 * copyMade hands the clipboard what made resolves to, as a promise, so the write starts while the click still
 * counts as one. Where made fails, its own failure is thrown: the clipboard's says only that the promise was
 * rejected.
 */
export async function copyMade(type: string, made: Promise<Blob>): Promise<void> {
  let failure: unknown;
  const item = new ClipboardItem({
    [type]: made.catch((error: unknown) => {
      failure = error;
      throw error;
    }),
  });
  try {
    await navigator.clipboard.write([item]);
  } catch (error) {
    throw failure ?? error;
  }
}

/** notExported says in a toast why an export made nothing. */
export function notExported(noun: string, error: unknown): void {
  notify(`The ${noun} was not exported: ${errorMessage(error)}`, "danger", 6000);
}

/**
 * exportPicture runs one picture item of a drawing's Export: its SVG or its PNG downloaded, or its PNG copied. A
 * toast says what was copied, or why nothing was exported.
 */
export async function exportPicture(drawing: Drawing, choice: PictureChoice): Promise<void> {
  const [picture, backdrop] = choice.split(":") as [keyof typeof drawingPictures, Backdrop];
  try {
    if (picture === "svg") {
      downloadFile(`${drawing.file}.svg`, "image/svg+xml", await drawing.svg(backdrop));
    } else if (picture === "png") {
      downloadFile(`${drawing.file}.png`, "image/png", await drawing.png(backdrop));
    } else {
      await copyMade("image/png", drawing.png(backdrop));
      notify(`Copied the ${drawing.noun} as an image`);
    }
  } catch (error) {
    notExported(drawing.noun, error);
  }
}
