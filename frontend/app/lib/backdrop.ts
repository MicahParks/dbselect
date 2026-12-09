/** Backdrop is what an exported image is drawn on: a scheme's surface, or nothing, in the scheme shown. */
export type Backdrop = "light" | "dark" | "transparent";

/** backdrops are the three, as an Export's submenu names them. */
export const backdrops: { backdrop: Backdrop; label: string }[] = [
  { backdrop: "light", label: "Light" },
  { backdrop: "dark", label: "Dark" },
  { backdrop: "transparent", label: "Transparent" },
];

/**
 * backdropHost adds to the page a hidden element of this size in the backdrop's scheme, the page's own for a
 * transparent one: what is drawn in it resolves every token as that scheme's, whichever the page shows. The caller
 * removes it.
 */
export function backdropHost(backdrop: Backdrop, width: number, height: number): HTMLDivElement {
  const host = document.createElement("div");
  if (backdrop !== "transparent") {
    host.className = `wa-${backdrop}`;
  }
  host.setAttribute("aria-hidden", "true");
  Object.assign(host.style, {
    position: "fixed",
    top: "0",
    left: `${-width - 100}px`,
    width: `${width}px`,
    height: `${height}px`,
    pointerEvents: "none",
  });
  document.body.append(host);
  return host;
}

/** imageCanvas is a canvas of this size for an exported image, and its 2D context to draw it with. */
export function imageCanvas(
  width: number,
  height: number,
): { canvas: HTMLCanvasElement; context: CanvasRenderingContext2D } {
  const canvas = document.createElement("canvas");
  canvas.width = width;
  canvas.height = height;
  const context = canvas.getContext("2d");
  if (!context) {
    throw new Error("The browser gave no canvas to draw the image on.");
  }
  return { canvas, context };
}

/** pngOf is what a canvas holds, as a PNG. */
export function pngOf(canvas: HTMLCanvasElement): Promise<Blob> {
  return new Promise((resolve, reject) =>
    canvas.toBlob(
      (blob) => (blob ? resolve(blob) : reject(new Error("The image could not be made."))),
      "image/png",
    ),
  );
}
