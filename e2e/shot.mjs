// Drives the dev app with Playwright and saves screenshots:
//   node e2e/shot.mjs <name> [--dark] [--size=1440x900] [--theme=x --palette=y --brand=z]
// STEPS names what to draw after the connect screen and the workspace: table structure menu edit insert viewer
// query explain activity diagram settings. A size of a phone's width (under 56rem) draws the compact window.
// Requires the compose database, the backend (--config .dev/config.json), and Vite on :5179.
import { chromium } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { steadyNetwork } from "./steady-network.ts";

const args = process.argv.slice(2);
const name = args.find((a) => !a.startsWith("--")) ?? "shot";
const dark = args.includes("--dark");
const [width, height] = (args.find((a) => a.startsWith("--size="))?.slice(7) ?? "1600x900")
  .split("x")
  .map(Number);
const params = new URLSearchParams();
for (const a of args) {
  const m = a.match(/^--(theme|palette|brand)=(.*)$/);
  if (m) params.set(m[1], m[2]);
}
const base = process.env.BASE_URL ?? "http://localhost:5179";
const outDir = process.env.OUT_DIR ?? ".dev/shots";
const steps = (process.env.STEPS ?? "").split(/\s+/).filter(Boolean);
mkdirSync(outDir, { recursive: true });

const browser = await chromium.launch(steadyNetwork);
const context = await browser.newContext({
  viewport: { width, height },
  colorScheme: dark ? "dark" : "light",
  hasTouch: width < 896,
});
const page = await context.newPage();
page.on("pageerror", (e) => console.error("pageerror:", e.message));
page.on("console", (m) => {
  if (m.type() === "error" || m.type() === "warning")
    console.error(`console.${m.type()}:`, m.text().slice(0, 400));
});

const shoot = async (part, settle = 600) => {
  await page.waitForTimeout(settle);
  await page.screenshot({ path: `${outDir}/${name}-${part}.png` });
};
const cell = (n) => page.locator("wa-data-grid.results").first().locator("[part~='cell']").nth(n);
// The connection's menu, under its name in the top bar.
const fromConnection = async (item) => {
  await page.locator(".connection-switch").click();
  await page.getByRole("menuitem", { name: item }).click();
};

try {
  const query = params.toString() ? `?${params}` : "";
  await page.goto(`${base}/connect${query}`);
  await page.getByRole("heading", { name: "Connect to a database" }).waitFor();
  // The License dialog or the reporting screen may open on a load: it is closed, never answered.
  await page.waitForTimeout(400);
  await page.keyboard.press("Escape");
  await shoot("connect");

  await page
    .locator("article.connection-card")
    .first()
    .getByRole("button", { name: "Connect", exact: true })
    .click();
  await page.waitForURL(/\/c\//);
  await shoot("workspace", 800);

  if (steps.includes("table")) {
    // A compact window keeps the catalog in a drawer.
    const sidebar = page.getByRole("button", { name: "Sidebar" });
    if (!(await page.getByRole("navigation", { name: "Database catalog" }).isVisible())) {
      await sidebar.click();
    }
    await page.locator(".catalog-schema").getByText("shop", { exact: true }).click();
    await page.locator("wa-tree-item[data-schema='shop'][data-name='customers']").click();
    await page.waitForURL(/\/t\//);
    await shoot("table", 1200);
    if (steps.includes("structure")) {
      await page.getByRole("tab", { name: /^Structure/ }).click();
      await shoot("structure", 800);
      await page.getByRole("tab", { name: /^Rows/ }).click();
    }
    if (steps.includes("menu")) {
      await cell(9).click({ button: "right" });
      await shoot("menu", 500);
      await page.keyboard.press("Escape");
    }
    if (steps.includes("edit")) {
      await cell(9).click({ button: "right" });
      await page.getByRole("menuitem", { name: "Edit value…" }).click();
      await shoot("edit");
      await page.getByRole("button", { name: "Cancel" }).first().click();
      await page.keyboard.press("Escape");
    }
    if (steps.includes("insert")) {
      await page.getByRole("button", { name: "Insert", exact: true }).click();
      await shoot("insert");
      await page.keyboard.press("Escape");
    }
    if (steps.includes("viewer")) {
      await cell(8).click();
      await shoot("viewer");
      await page.keyboard.press("Escape");
    }
    await page.waitForTimeout(300);
  }
  if (steps.includes("query")) {
    await page
      .getByRole("navigation", { name: "Open tabs" })
      .getByRole("button", { name: "New query" })
      .click();
    await page.waitForURL(/\/q\//);
    await page.locator(".query-pane .cm-content").click();
    await page.keyboard.insertText(
      process.env.SQL ??
        "SELECT c.id, c.name, c.email, c.active, c.tags, c.profile, c.signed_up, c.notes\nFROM shop.customers c\nORDER BY c.id\nLIMIT 200",
    );
    await page.keyboard.press("ControlOrMeta+Enter");
    await shoot("query", 1500);
    if (steps.includes("explain")) {
      // In a narrow pane Explain is under the toolbar's More.
      const explain = page.locator(".query-toolbar").getByRole("button", { name: "Explain" });
      if (await explain.isVisible()) {
        await explain.click();
      } else {
        await page.locator(".query-toolbar").getByRole("button", { name: "More" }).click();
        await page.getByRole("menuitem", { name: "Explain", exact: true }).hover();
      }
      await page.getByRole("menuitem", { name: "Explain analyze" }).click();
      await shoot("explain", 1500);
    }
  }
  if (steps.includes("activity")) {
    await fromConnection("Server activity");
    await shoot("activity", 1200);
  }
  if (steps.includes("diagram")) {
    await fromConnection("ER diagram");
    await shoot("diagram", 1500);
  }
  if (steps.includes("settings")) {
    for (const [slug, path] of [
      ["general", "/settings"],
      ["ai-clients", "/settings/mcp"],
      ["privacy", "/settings/reporting"],
      ["config-file", "/settings/transfer"],
    ]) {
      await page.goto(`${base}${path}`);
      await page.getByRole("navigation", { name: "Settings" }).waitFor();
      await page.waitForTimeout(400);
      await page.keyboard.press("Escape");
      await shoot(`settings-${slug}`, 800);
    }
  }
} catch (err) {
  console.error(String(err).slice(0, 400));
  await page.screenshot({ path: `${outDir}/${name}-failed.png` });
  await browser.close();
  process.exit(1);
}
await browser.close();
console.log("saved", `${outDir}/${name}-*.png`);
