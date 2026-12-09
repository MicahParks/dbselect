/**
 * ChartTheme is what Web Awesome's chart does not theme itself, resolved from the scheme: the right axis and
 * the reference lines, which it has no CSS for.
 */
export interface ChartTheme {
  text: string;
  grid: string;
  surface: string;
  /** reference is a reference line's color, and band a band's fill. */
  reference: string;
  band: string;
  font: { family: string; size: number };
  titleFont: { family: string; size: number; weight: number };
}

/** canvasColor is a computed color as a canvas takes it: Chrome computes a mix as color(srgb …), which Chart.js cannot read. */
function canvasColor(computed: string): string {
  if (!computed.startsWith("color(srgb ")) {
    return computed;
  }
  const [r = 0, g = 0, b = 0, a = 1] = (computed.match(/[\d.]+/g) ?? []).map(Number);
  return `rgba(${Math.round(r * 255)}, ${Math.round(g * 255)}, ${Math.round(b * 255)}, ${a})`;
}

/**
 * chartTheme resolves, from the theme and scheme root is in, what Web Awesome's chart does not theme itself: the
 * tokens it uses for its own axes, for the right axis and the reference lines to match.
 */
export function chartTheme(root: HTMLElement = document.body): ChartTheme {
  const probe = document.createElement("span");
  probe.hidden = true;
  root.append(probe);
  try {
    const style = getComputedStyle(probe);
    const color = (value: string) => {
      probe.style.color = value;
      return canvasColor(style.color);
    };
    const font = (size: string, weight: string) => {
      probe.style.fontFamily = "var(--wa-font-family-body)";
      probe.style.fontSize = size;
      probe.style.fontWeight = weight;
      return {
        family: style.fontFamily,
        size: parseFloat(style.fontSize),
        weight: Number(style.fontWeight),
      };
    };
    const body = font("var(--wa-font-size-xs)", "var(--wa-font-weight-body)");
    return {
      text: color("var(--wa-color-text-quiet)"),
      grid: color("var(--wa-color-neutral-border-quiet)"),
      surface: color("var(--wa-color-surface-default)"),
      reference: color("var(--wa-color-text-normal)"),
      band: color("color-mix(in srgb, var(--wa-color-neutral-50) 14%, transparent)"),
      font: { family: body.family, size: body.size },
      titleFont: font("var(--wa-font-size-m)", "var(--wa-font-weight-bold)"),
    };
  } finally {
    probe.remove();
  }
}
