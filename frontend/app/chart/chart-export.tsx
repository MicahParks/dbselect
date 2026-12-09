import type { RefObject } from "react";

import { ExportDropdown, PictureItems } from "~/components/export-dropdown";
import { notify } from "~/components/toast";
import { errorMessage } from "~/lib/api";
import type { Backdrop } from "~/lib/backdrop";
import { downloadFile } from "~/lib/download";
import type { ChartViewHandle } from "./chart-view";

/** pictures are the ways the chart is exported, as Export names them. */
const pictures = { download: "Download PNG", copy: "Copy image" } as const;

/** ChartExport downloads the chart drawn as a PNG, or copies it as one, on the backdrop chosen. */
export function ChartExport({
  chart,
  filename,
}: {
  chart: RefObject<ChartViewHandle | null>;
  filename: string;
}) {
  const select = async (value: string) => {
    const [action, backdrop] = value.split(":") as [keyof typeof pictures, Backdrop];
    const handle = chart.current;
    if (!handle) {
      return;
    }
    try {
      if (action === "download") {
        downloadFile(`${filename}.png`, "image/png", await handle.image(backdrop));
      } else {
        // The item takes the image as a promise, so the write starts while the click still counts as one.
        await navigator.clipboard.write([
          new ClipboardItem({ "image/png": handle.image(backdrop) }),
        ]);
        notify("Copied the chart as an image");
      }
    } catch (error) {
      notify(`The chart was not exported: ${errorMessage(error)}`, "danger", 6000);
    }
  };
  return (
    <ExportDropdown onSelect={(value) => void select(value)}>
      <PictureItems pictures={pictures} />
    </ExportDropdown>
  );
}
