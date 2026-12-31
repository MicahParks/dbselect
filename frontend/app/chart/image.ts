import type WaChart from "@awesome.me/webawesome-pro/dist/components/chart/chart.js";

import { type Backdrop, backdropHost, imageCanvas, pngOf } from "~/lib/backdrop";
import type { ChartConfig } from "./config";
import { chartTheme, type ChartTheme } from "./theme";

/** SCALE is how many image pixels an exported chart has for each of its CSS pixels on screen. */
const SCALE = 2;

const frame = () => new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));

/** LABEL is the text of a chart drawn for a document, which may show it a little smaller than it was drawn. */
const LABEL = "14px";

/** ImageSize is an image's size in the CSS pixels a chart is laid out in, before SCALE. */
export interface ImageSize {
  width: number;
  height: number;
}

/**
 * chartImage draws the chart shown again in a hidden <wa-chart> of the same size, in the backdrop's scheme and
 * at SCALE, and returns it as a PNG. The copy is drawn in a .wa-light or .wa-dark element, so every token it and
 * chartTheme resolve is that scheme's, whichever the page shows. Given a size, it is drawn for a document: at that
 * size, on no ground, since the document has its own.
 */
export async function chartImage(
  shown: WaChart,
  configFor: (theme: ChartTheme) => ChartConfig,
  backdrop: Backdrop,
  size?: ImageSize,
): Promise<Blob> {
  const drawn = shown.chart;
  if (!drawn) {
    throw new Error("The chart is not drawn yet.");
  }
  const { width, height } = size ?? drawn;
  const host = backdropHost(backdrop, width, height);
  if (size) {
    host.style.setProperty("--wa-font-size-xs", LABEL);
  }
  try {
    const theme = chartTheme(host);
    const config = configFor(theme);
    const copy = document.createElement("wa-chart");
    copy.label = shown.label;
    copy.stacked = shown.stacked;
    copy.indexAxis = shown.indexAxis;
    copy.grid = shown.grid;
    copy.xLabel = shown.xLabel;
    copy.yLabel = shown.yLabel;
    copy.withoutAnimation = true;
    copy.config = {
      ...config,
      options: { ...config.options, devicePixelRatio: SCALE },
    } as unknown as WaChart["config"];
    Object.assign(copy.style, { width: "100%", height: "100%", aspectRatio: "auto" });
    host.append(copy);
    for (let i = 0; !copy.chart; i++) {
      if (i > 120) {
        throw new Error("The chart could not be drawn for export.");
      }
      await frame();
    }
    await frame();
    const canvas = copy.chart.canvas;
    const { canvas: image, context } = imageCanvas(canvas.width, canvas.height);
    if (backdrop !== "transparent" && !size) {
      context.fillStyle = theme.surface;
      context.fillRect(0, 0, image.width, image.height);
    }
    context.drawImage(canvas, 0, 0);
    return await pngOf(image);
  } finally {
    host.remove();
  }
}
