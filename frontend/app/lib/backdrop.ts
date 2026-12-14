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

/** A Paint is a computed fill or stroke as any viewer reads it: none, or an sRGB color and its opacity. */
export type Paint = "none" | { color: string; opacity: number };

/**
 * painter answers a computed color as a Paint. The theme's colors are oklch, which only a browser reads: a canvas
 * says which sRGB pixel each is.
 */
export function painter(): (computed: string) => Paint {
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = 1;
  const context = canvas.getContext("2d", { willReadFrequently: true });
  if (!context) {
    throw new Error("The browser gave no canvas to read the picture's colors with.");
  }
  const known = new Map<string, Paint>([["none", "none"]]);
  return (computed) => {
    let paint = known.get(computed);
    if (!paint) {
      context.clearRect(0, 0, 1, 1);
      context.fillStyle = computed;
      context.fillRect(0, 0, 1, 1);
      const [r = 0, g = 0, b = 0, a = 0] = context.getImageData(0, 0, 1, 1).data;
      const hex = [r, g, b].map((v) => v.toString(16).padStart(2, "0")).join("");
      paint = a === 0 ? "none" : { color: `#${hex}`, opacity: a / 255 };
      known.set(computed, paint);
    }
    return paint;
  };
}

/**
 * familyOf is a computed font family as an attribute holds it. The bundled font goes by its package's name for it,
 * "… Variable", which no installed copy answers to, so the font's own name follows that one; and the generic
 * monospace, which every viewer has, ends the list.
 */
export function familyOf(computed: string): string {
  const family = computed
    .replaceAll('"', "'")
    .replace(/'([^']+) Variable'/g, "'$1 Variable', '$1'");
  return /(^|,)\s*monospace\s*$/.test(family) ? family : `${family}, monospace`;
}
