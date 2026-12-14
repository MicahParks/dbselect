/**
 * A connection's color, as a saved connection keeps it ("#rrggbb"): the colors the form suggests, and the ink
 * that reads on any of them.
 */

import type { CSSProperties } from "react";

export interface Swatch {
  color: string;
  label: string;
}

/** SWATCHES are the form's suggestions. Each is a value the config file keeps, written as the file writes it. */
export const SWATCHES: Swatch[] = [
  { color: "#dc2626", label: "Red" },
  { color: "#ea580c", label: "Orange" },
  { color: "#eab308", label: "Yellow" },
  { color: "#16a34a", label: "Green" },
  { color: "#2563eb", label: "Blue" },
  { color: "#9333ea", label: "Purple" },
];

/** Ink is which of the two inks a fill is read under: black, or white. */
export type Ink = "dark" | "light";

/** validColor reports a color as a saved connection keeps one. */
export function validColor(color: string): boolean {
  return /^#[0-9a-f]{6}$/i.test(color);
}

/** colorText names a color for a reader: a suggestion's name, else the color as written. */
export function colorText(color: string): string {
  const swatch = SWATCHES.find((s) => s.color === color.toLowerCase());
  return swatch?.label ?? color.toLowerCase();
}

/** luminance is WCAG 2's relative luminance of a "#rrggbb" color: 0 for black, 1 for white. */
export function luminance(color: string): number {
  const channel = (at: number) => {
    const c = Number.parseInt(color.slice(at, at + 2), 16) / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * channel(1) + 0.7152 * channel(3) + 0.0722 * channel(5);
}

/** contrast is WCAG 2's contrast ratio between two luminances, 1 to 21. */
export function contrast(a: number, b: number): number {
  return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
}

/**
 * inkOn is the ink that reads on a fill of color: black or white, whichever contrasts with it more. One of the
 * two is always past 4.5 to 1, WCAG AA for text of any size, since the two ratios multiply to 21.
 */
export function inkOn(color: string): Ink {
  const l = luminance(color);
  return contrast(l, 0) >= contrast(l, 1) ? "dark" : "light";
}

/**
 * markOf is what an element painted in a connection's color takes: the color as --db-mark and the ink that
 * reads on it as data-mark-ink. Undefined is no color, or one the app cannot paint.
 */
export function markOf(color: string): { "data-mark-ink": Ink; style: CSSProperties } | undefined {
  if (!validColor(color)) {
    return undefined;
  }
  return { "data-mark-ink": inkOn(color), style: { "--db-mark": color } as CSSProperties };
}
