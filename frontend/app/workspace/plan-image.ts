import { createElement } from "react";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";

import { type Backdrop, backdropHost, familyOf, imageCanvas, painter, pngOf } from "~/lib/backdrop";
import type { Flame, FlameCell } from "./flame";
import type { Step } from "./plan";
import { FlameCells } from "./plan-flame";

/** WIDTH is how wide an exported flame graph is drawn, in CSS pixels, and SCALE its PNG's pixels for each. */
const WIDTH = 1200;
const SCALE = 2;

const SVG = "http://www.w3.org/2000/svg";

interface Box {
  x: number;
  y: number;
  width: number;
  height: number;
  fill: string;
}

/** A Word is a label cut to the room it has, written from its left at the middle of its line. */
interface Word {
  text: string;
  /** font is a CSS font, as the page computed the label's. */
  font: string;
  family: string;
  size: string;
  weight: string;
  fill: string;
  x: number;
  y: number;
}

/** A Picture is a flame graph as shapes and words, read back from the page that drew it. */
interface Picture {
  width: number;
  height: number;
  /** surface is the backdrop's color, where it has one. */
  surface?: string;
  boxes: Box[];
  words: Word[];
}

/** The graph an export draws: what the screen shows, a zoom included. */
export interface FlameShown {
  flame: Flame;
  steps: Step[];
  cells: FlameCell[];
}

/** fitted is text cut to a width with an ellipsis, or nothing where not even a letter fits. */
function fitted(context: CanvasRenderingContext2D, text: string, width: number): string {
  if (context.measureText(text).width <= width) {
    return text;
  }
  let kept = 0;
  for (let low = 1, high = text.length - 1; low <= high;) {
    const middle = (low + high) >> 1;
    if (context.measureText(`${text.slice(0, middle)}…`).width <= width) {
      kept = middle;
      low = middle + 1;
    } else {
      high = middle - 1;
    }
  }
  return kept === 0 ? "" : `${text.slice(0, kept).trimEnd()}…`;
}

/**
 * pictureOf draws the graph's own cells in a hidden element of the backdrop's scheme, WIDTH wide, and reads back
 * what the stylesheet made of them: each cell's and each mark's box and color, and their words as far as each
 * fits, in the fonts the page has loaded.
 */
async function pictureOf(shown: FlameShown, backdrop: Backdrop): Promise<Picture> {
  const host = backdropHost(backdrop, WIDTH, 1);
  const root = createRoot(host);
  try {
    flushSync(() => root.render(createElement(FlameCells, shown)));
    const cells = host.querySelector<HTMLElement>(".flame-cells");
    if (!cells) {
      throw new Error("The flame graph could not be drawn for export.");
    }
    const paint = painter();
    const colorOf = (computed: string) => {
      const p = paint(computed);
      return p === "none" ? undefined : p.color;
    };
    const { context } = imageCanvas(1, 1);
    const origin = cells.getBoundingClientRect();
    const picture: Picture = {
      width: WIDTH,
      height: Math.ceil(origin.height),
      boxes: [],
      words: [],
    };
    if (backdrop !== "transparent") {
      host.style.backgroundColor = "var(--wa-color-surface-default)";
      picture.surface = colorOf(getComputedStyle(host).backgroundColor);
    }
    const labels = [
      ...cells.querySelectorAll<HTMLElement>(".flame-mark, .flame-label, .flame-value"),
    ];
    await Promise.all(
      labels.map((label) => {
        const style = getComputedStyle(label);
        return document.fonts.load(
          `${style.fontWeight} ${style.fontSize} ${style.fontFamily}`,
          label.textContent ?? "",
        );
      }),
    );
    for (const el of cells.querySelectorAll<HTMLElement>(".flame-cell, .flame-mark")) {
      const style = getComputedStyle(el);
      const rect = el.getBoundingClientRect();
      // A cell's right and bottom borders are the gap between it and the next, and take no color.
      const width = rect.width - (parseFloat(style.borderRightWidth) || 0);
      const height = rect.height - (parseFloat(style.borderBottomWidth) || 0);
      const fill = colorOf(style.backgroundColor);
      if (fill && width > 0 && height > 0) {
        picture.boxes.push({ x: rect.x - origin.x, y: rect.y - origin.y, width, height, fill });
      }
    }
    for (const el of labels) {
      const style = getComputedStyle(el);
      const rect = el.getBoundingClientRect();
      const fill = colorOf(style.color);
      if (rect.width === 0 || rect.height === 0 || !fill) {
        continue;
      }
      context.font = `${style.fontWeight} ${style.fontSize} ${style.fontFamily}`;
      // The room is the label's box less its padding: half a pixel more forgives the page's rounding.
      const before = parseFloat(style.paddingLeft) || 0;
      const room = rect.width - before - (parseFloat(style.paddingRight) || 0) + 0.5;
      const text = fitted(context, el.textContent ?? "", room);
      if (text) {
        // A mark's one letter sits in the middle of its square.
        const inset = el.classList.contains("flame-mark")
          ? (rect.width - context.measureText(text).width) / 2
          : before;
        picture.words.push({
          text,
          font: context.font,
          family: familyOf(style.fontFamily),
          size: String(parseFloat(style.fontSize)),
          weight: style.fontWeight,
          fill,
          x: rect.x - origin.x + inset,
          y: rect.y - origin.y + rect.height / 2,
        });
      }
    }
    return picture;
  } finally {
    root.unmount();
    host.remove();
  }
}

/** flameSvg is the graph as an SVG file's text on the backdrop, its font named and not carried. */
export async function flameSvg(shown: FlameShown, backdrop: Backdrop): Promise<string> {
  const picture = await pictureOf(shown, backdrop);
  const svg = document.createElementNS(SVG, "svg");
  const add = (name: string, attributes: Record<string, string | number>, text?: string) => {
    const el = document.createElementNS(SVG, name);
    for (const [attribute, value] of Object.entries(attributes)) {
      el.setAttribute(attribute, String(value));
    }
    el.textContent = text ?? null;
    svg.append(el);
  };
  svg.setAttribute("viewBox", `0 0 ${picture.width} ${picture.height}`);
  svg.setAttribute("width", String(picture.width));
  svg.setAttribute("height", String(picture.height));
  add("title", {}, "Flame graph of a query plan");
  if (picture.surface) {
    add("rect", { width: picture.width, height: picture.height, fill: picture.surface });
  }
  for (const { fill, ...box } of picture.boxes) {
    add("rect", { ...box, fill });
  }
  for (const word of picture.words) {
    add(
      "text",
      {
        x: word.x,
        y: word.y,
        fill: word.fill,
        "font-family": word.family,
        "font-size": word.size,
        "font-weight": word.weight,
        "dominant-baseline": "central",
      },
      word.text,
    );
  }
  return new XMLSerializer().serializeToString(svg);
}

/** flamePng is the same picture as a PNG at SCALE, written in the page's own fonts. */
export async function flamePng(shown: FlameShown, backdrop: Backdrop): Promise<Blob> {
  const picture = await pictureOf(shown, backdrop);
  const { canvas, context } = imageCanvas(picture.width * SCALE, picture.height * SCALE);
  context.scale(SCALE, SCALE);
  if (picture.surface) {
    context.fillStyle = picture.surface;
    context.fillRect(0, 0, picture.width, picture.height);
  }
  for (const box of picture.boxes) {
    context.fillStyle = box.fill;
    context.fillRect(box.x, box.y, box.width, box.height);
  }
  for (const word of picture.words) {
    context.font = word.font;
    context.fillStyle = word.fill;
    // A canvas's middle baseline is not SVG's central one: half the font's ascent less its descent over the
    // alphabetic one is.
    const { fontBoundingBoxAscent: up, fontBoundingBoxDescent: down } = context.measureText("");
    context.fillText(word.text, word.x, word.y + (up - down) / 2);
  }
  return await pngOf(canvas);
}
