import { createElement } from "react";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";

import { type Backdrop, backdropHost, imageCanvas, pngOf } from "~/lib/backdrop";
import { Drawing } from "./drawing";
import type { Layout } from "./layout";

/** SCALE is how many image pixels an exported diagram's PNG has for each unit of its layout. */
const SCALE = 2;
/** AREA is the most pixels a canvas of Chromium's holds: one past it draws nothing and gives no image. */
const AREA = 16384 * 16384;

const SVG = "http://www.w3.org/2000/svg";

/** A Paint is a computed fill or stroke as any viewer reads it: none, or an sRGB color and its opacity. */
type Paint = "none" | { color: string; opacity: number };

/**
 * painter answers a computed color as a Paint. The theme's colors are oklch, which only a browser reads: a canvas
 * says which sRGB pixel each is.
 */
function painter(): (computed: string) => Paint {
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = 1;
  const context = canvas.getContext("2d", { willReadFrequently: true });
  if (!context) {
    throw new Error("The browser gave no canvas to read the diagram's colors with.");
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

/** px is a computed length as an SVG attribute takes it, in user units. */
const px = (computed: string) => computed.replaceAll("px", "").replaceAll(",", "");

/**
 * familyOf is a computed font family as an attribute holds it. The bundled font goes by its package's name for it,
 * "… Variable", which no installed copy answers to, so the font's own name follows that one; and the generic
 * monospace, which every viewer has, ends the list.
 */
function familyOf(computed: string): string {
  const family = computed
    .replaceAll('"', "'")
    .replace(/'([^']+) Variable'/g, "'$1 Variable', '$1'");
  return /(^|,)\s*monospace\s*$/.test(family) ? family : `${family}, monospace`;
}

/**
 * inline writes onto copy, as presentation attributes, what the stylesheet gives from: its fill and stroke, and
 * for text its font where that is not the root's, so the picture needs no stylesheet.
 */
function inline(
  from: Element,
  copy: Element,
  paint: (computed: string) => Paint,
  root: { family: string; size: string },
): void {
  const style = getComputedStyle(from);
  const set = (name: string, computed: string) => {
    const p = paint(computed);
    copy.setAttribute(name, p === "none" ? "none" : p.color);
    if (p !== "none" && p.opacity < 1) {
      copy.setAttribute(`${name}-opacity`, p.opacity.toFixed(2));
    }
    return p !== "none";
  };
  set("fill", style.fill);
  if (style.stroke !== "none" && set("stroke", style.stroke)) {
    copy.setAttribute("stroke-width", px(style.strokeWidth));
    if (style.strokeDasharray !== "none") {
      copy.setAttribute("stroke-dasharray", px(style.strokeDasharray));
    }
  }
  if (style.opacity !== "1") {
    copy.setAttribute("opacity", style.opacity);
  }
  if (from.localName !== "text") {
    return;
  }
  const family = familyOf(style.fontFamily);
  if (family !== root.family) {
    copy.setAttribute("font-family", family);
  }
  if (px(style.fontSize) !== root.size) {
    copy.setAttribute("font-size", px(style.fontSize));
  }
  if (style.fontWeight !== "400") {
    copy.setAttribute("font-weight", style.fontWeight);
  }
}

/** A Word is a text of the picture as a canvas writes it: its font and ink, and where it stands. */
interface Word {
  text: string;
  /** font is a CSS font, as the page computed the text's. */
  font: string;
  fill: string;
  align: CanvasTextAlign;
  /** central is a text whose y is the middle of its font's ascent and descent, not its baseline. */
  central: boolean;
  x: number;
  y: number;
  /** at takes the text's own coordinates to the picture's. */
  at: DOMMatrix;
}

const aligns: Record<string, CanvasTextAlign> = { start: "left", middle: "center", end: "right" };

function wordOf(text: SVGTextElement, paint: (computed: string) => Paint): Word {
  const style = getComputedStyle(text);
  const fill = paint(style.fill);
  return {
    text: text.textContent ?? "",
    font: `${style.fontWeight} ${style.fontSize} ${style.fontFamily}`,
    fill: fill === "none" ? "transparent" : fill.color,
    align: aligns[style.textAnchor] ?? "left",
    central: style.dominantBaseline === "central",
    x: text.x.baseVal[0]?.value ?? 0,
    y: text.y.baseVal[0]?.value ?? 0,
    at: text.getCTM() ?? new DOMMatrix(),
  };
}

/**
 * picture is the layout at 100% as an SVG that stands alone, with its texts as a canvas writes them. The tab's own
 * Drawing draws it in a hidden element of the backdrop's scheme, so every color and font read back is that scheme's.
 * On a copy, each is written as an attribute and the classes go; a key's marks take its line's color in place of
 * context-stroke, which not every viewer reads; and the scheme's surface is laid under it all, but for a
 * transparent backdrop.
 */
function picture(
  layout: Layout,
  schema: string,
  backdrop: Backdrop,
): { svg: SVGSVGElement; words: Word[]; width: number; height: number } {
  const width = Math.ceil(layout.width);
  const height = Math.ceil(layout.height);
  const host = backdropHost(backdrop, width, height);
  const root = createRoot(host);
  try {
    flushSync(() =>
      root.render(
        createElement(
          "svg",
          { viewBox: `0 0 ${width} ${height}`, width, height },
          createElement(Drawing, { layout, uid: "er" }),
        ),
      ),
    );
    const drawn = host.querySelector("svg");
    const text = drawn?.querySelector("text");
    if (!drawn || !text) {
      throw new Error("The diagram could not be drawn for export.");
    }
    const paint = painter();
    const type = getComputedStyle(text);
    const font = { family: familyOf(type.fontFamily), size: px(type.fontSize) };
    const svg = drawn.cloneNode(true) as SVGSVGElement;
    svg.setAttribute("xmlns", SVG);
    svg.setAttribute("font-family", font.family);
    svg.setAttribute("font-size", font.size);
    const words: Word[] = [];
    const copies = svg.querySelectorAll("*");
    drawn.querySelectorAll("*").forEach((from, i) => {
      const copy = copies[i]!;
      copy.removeAttribute("class");
      copy.removeAttribute("data-table");
      const painted = from instanceof SVGGeometryElement || from instanceof SVGTextElement;
      if (painted && !from.closest("defs")) {
        inline(from, copy, paint, font);
      }
      if (from instanceof SVGTextElement) {
        words.push(wordOf(from, paint));
      }
    });
    const line = svg.querySelector("[marker-end]")?.getAttribute("stroke");
    if (line) {
      for (const mark of svg.querySelectorAll("marker > *")) {
        mark.setAttribute("fill", line);
      }
    } else {
      svg.querySelector("defs")?.remove();
    }
    const title = document.createElementNS(SVG, "title");
    title.textContent = `ER diagram of ${schema}`;
    svg.prepend(title);
    if (backdrop !== "transparent") {
      host.style.backgroundColor = "var(--wa-color-surface-default)";
      const surface = paint(getComputedStyle(host).backgroundColor);
      const under = document.createElementNS(SVG, "rect");
      under.setAttribute("width", String(width));
      under.setAttribute("height", String(height));
      under.setAttribute("fill", surface === "none" ? "none" : surface.color);
      title.after(under);
    }
    return { svg, words, width, height };
  } finally {
    root.unmount();
    host.remove();
  }
}

/** diagramSvg is the layout as an SVG file's text on the backdrop, its font named and not carried. */
export function diagramSvg(layout: Layout, schema: string, backdrop: Backdrop): string {
  return new XMLSerializer().serializeToString(picture(layout, schema, backdrop).svg);
}

/**
 * diagramPng is the same picture as a PNG at SCALE: its shapes drawn as the SVG, and its texts, which nothing of
 * the drawing lies over, written on the canvas over them. An SVG drawn as an image reaches none of the page's
 * fonts, and one that carries its own is drawn before they have loaded, with no text at all; a canvas writes in
 * the page's, once the page says they are loaded.
 */
export async function diagramPng(
  layout: Layout,
  schema: string,
  backdrop: Backdrop,
): Promise<Blob> {
  if (layout.width * SCALE * layout.height * SCALE > AREA) {
    throw new Error("The diagram is too large for a PNG. Download the SVG, which has no limit.");
  }
  const { svg, words, width, height } = picture(layout, schema, backdrop);
  for (const text of svg.querySelectorAll("text")) {
    text.remove();
  }
  const written = new Map<string, string>();
  for (const word of words) {
    written.set(word.font, (written.get(word.font) ?? "") + word.text);
  }
  await Promise.all([...written].map(([font, text]) => document.fonts.load(font, text)));
  const shapes = new XMLSerializer().serializeToString(svg);
  const url = URL.createObjectURL(new Blob([shapes], { type: "image/svg+xml" }));
  try {
    const image = new Image();
    image.src = url;
    await image.decode();
    const { canvas, context } = imageCanvas(width * SCALE, height * SCALE);
    context.drawImage(image, 0, 0, canvas.width, canvas.height);
    for (const word of words) {
      context.setTransform(new DOMMatrix().scale(SCALE).multiply(word.at));
      context.font = word.font;
      context.fillStyle = word.fill;
      context.textAlign = word.align;
      // A canvas's middle baseline is not SVG's central one, half the font's ascent less its descent over the
      // alphabetic: written so, a text lands on the very pixels the SVG gives it.
      const { fontBoundingBoxAscent: up, fontBoundingBoxDescent: down } = context.measureText("");
      context.fillText(word.text, word.x, word.y + (word.central ? (up - down) / 2 : 0));
    }
    return await pngOf(canvas);
  } finally {
    URL.revokeObjectURL(url);
  }
}
