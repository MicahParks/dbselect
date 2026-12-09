import type { Scheme } from "./scheme";

// The theme classes applied to <html>. In development, URL parameters (?theme=glossy&palette=elegant&brand=indigo)
// override them so the contact sheet can render every theme.
const THEME = { theme: "brutalist", palette: "default", brand: "" };

export function themeClasses(params?: URLSearchParams): string[] {
  const theme = params?.get("theme") ?? THEME.theme;
  const palette = params?.get("palette") ?? THEME.palette;
  const brand = params?.get("brand") ?? THEME.brand;
  const classes = [`wa-theme-${theme}`, `wa-palette-${palette}`];
  if (brand) {
    classes.push(`wa-brand-${brand}`);
  }
  return classes;
}

const themeStyles = import.meta.glob(
  "/node_modules/@awesome.me/webawesome-pro/dist/styles/themes/*.css",
);
const paletteStyles = import.meta.glob(
  "/node_modules/@awesome.me/webawesome-pro/dist/styles/color/palettes/*.css",
);

/** applyThemeFromLocation loads and applies a theme named in the URL; development only. */
export async function applyThemeFromLocation(): Promise<void> {
  if (!import.meta.env.DEV) {
    return;
  }
  const params = new URLSearchParams(window.location.search);
  if (
    !params.has("theme") &&
    !params.has("palette") &&
    !params.has("brand") &&
    !params.has("scheme")
  ) {
    return;
  }
  const theme = params.get("theme");
  const palette = params.get("palette");
  const loaders = [
    theme && theme !== "default"
      ? themeStyles[`/node_modules/@awesome.me/webawesome-pro/dist/styles/themes/${theme}.css`]
      : undefined,
    palette
      ? paletteStyles[
          `/node_modules/@awesome.me/webawesome-pro/dist/styles/color/palettes/${palette}.css`
        ]
      : undefined,
  ];
  await Promise.all(loaders.map((load) => load?.()));
  const root = document.documentElement;
  for (const cls of [...root.classList]) {
    if (
      cls.startsWith("wa-theme-") ||
      cls.startsWith("wa-palette-") ||
      cls.startsWith("wa-brand-")
    ) {
      root.classList.remove(cls);
    }
  }
  root.classList.add(...themeClasses(params));
  const scheme = params.get("scheme") as Scheme | null;
  if (scheme === "dark" || scheme === "light") {
    root.classList.toggle("wa-dark", scheme === "dark");
    root.classList.toggle("wa-light", scheme === "light");
  }
}
