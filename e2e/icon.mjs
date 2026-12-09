// Rasterizes the built favicon into the desktop shell's icons: `just icon`.
// desktop/icon.png: the glyph fills the 824px body of macOS's 1024px icon grid, on a transparent canvas, in the light
// scheme's fill. desktop/linux/icons/<n>x<n>.png: the same drawing at each size the hicolor theme has, which has no 1024.
import { chromium } from "@playwright/test";
import { mkdirSync, readFileSync, rmSync } from "node:fs";
import path from "node:path";

const CANVAS = 1024;
const BODY = 824;
const LINUX_SIZES = [16, 24, 32, 48, 64, 128, 256, 512];
const app = path.resolve(import.meta.dirname, "..");
const svg = readFileSync(path.join(app, "frontend/build/client/favicon.svg")).toString("base64");
const linuxDir = path.join(app, "desktop/linux/icons");
const targets = [
  { size: CANVAS, file: path.join(app, "desktop/icon.png") },
  ...LINUX_SIZES.map((size) => ({ size, file: path.join(linuxDir, `${size}x${size}.png`) })),
];

rmSync(linuxDir, { recursive: true, force: true });
mkdirSync(linuxDir, { recursive: true });
const browser = await chromium.launch();
try {
  const page = await browser.newPage({ colorScheme: "light" });
  for (const { size, file } of targets) {
    const body = (size * BODY) / CANVAS;
    await page.setViewportSize({ width: size, height: size });
    await page.setContent(
      `<body style="margin:0;height:100vh;display:grid;place-items:center;background:transparent">` +
        `<img style="width:${body}px;height:${body}px" src="data:image/svg+xml;base64,${svg}"></body>`,
    );
    await page.locator("img").evaluate((img) => img.decode());
    await page.screenshot({ path: file, omitBackground: true });
    console.log(`wrote ${file}`);
  }
} finally {
  await browser.close();
}
