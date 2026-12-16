// Renders the workspace under every Web Awesome theme, light and dark, for the theme contact sheet.
//   node e2e/themes.mjs            -> .dev/themes/<theme>-<scheme>.png
import { chromium } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { steadyNetwork } from "./steady-network.ts";

const palettes = {
  default: "default",
  awesome: "bright",
  shoelace: "shoelace",
  active: "rudimentary",
  brutalist: "default",
  glossy: "elegant",
  matter: "mild",
  mellow: "natural",
  playful: "rudimentary",
  premium: "anodized",
  tailspin: "vogue",
};
const themes = (process.env.THEMES ?? Object.keys(palettes).join(",")).split(",");
const schemes = (process.env.SCHEMES ?? "light,dark").split(",");
const base = process.env.BASE_URL ?? "http://localhost:5179";
const outDir = process.env.OUT_DIR ?? ".dev/themes";
mkdirSync(outDir, { recursive: true });

const browser = await chromium.launch(steadyNetwork);
for (const theme of themes) {
  for (const scheme of schemes) {
    const context = await browser.newContext({
      viewport: { width: 1600, height: 900 },
      colorScheme: scheme === "dark" ? "dark" : "light",
    });
    const page = await context.newPage();
    try {
      await page.goto(
        `${base}/connect?theme=${theme}&palette=${palettes[theme] ?? "default"}&scheme=${scheme}`,
      );
      await page.getByRole("heading", { name: "Connect to a database" }).waitFor();
      await page.getByRole("button", { name: "Connect" }).first().click();
      await page.waitForURL(/\/c\//);
      await page.getByText("shop", { exact: true }).first().click();
      await page.waitForTimeout(300);
      await page.locator("wa-tree-item[data-schema='shop'][data-name='orders']").click();
      await page.waitForURL(/\/t\//);
      await page.waitForTimeout(600);
      await page.getByRole("button", { name: "New query" }).click();
      await page.waitForURL(/\/q\//);
      await page.locator(".cm-content").click();
      await page.keyboard.insertText(
        "SELECT o.id, c.name, o.status, o.total, o.placed_at, c.profile\nFROM shop.orders o JOIN shop.customers c ON c.id = o.customer_id\nWHERE o.status <> 'cancelled'\nORDER BY o.placed_at DESC\nLIMIT 500",
      );
      await page.keyboard.press("ControlOrMeta+Enter");
      await page.waitForTimeout(1500);
      await page.screenshot({ path: `${outDir}/${theme}-${scheme}.png` });
      console.log("saved", theme, scheme);
    } catch (err) {
      console.error("failed", theme, scheme, String(err).slice(0, 200));
      await page.screenshot({ path: `${outDir}/${theme}-${scheme}-failed.png` }).catch(() => {});
    } finally {
      await context.close();
    }
  }
}
await browser.close();
