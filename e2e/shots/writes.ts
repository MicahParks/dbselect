// The shots of what is asked before it is written, or taken back after: an AI client's write waiting to be approved,
// a commit that can be undone, what a structure change blocks, what uses a table, and a schema's test data planned.
// The commit goes to a region's database, where its shot puts the rows back; nothing else here is written.
import type { Page } from "@playwright/test";
import { connectionMenu, openDialog, pendingBar, structureBar } from "../tests/screens.ts";
import type { Config } from "./config.ts";
import { asSuperuser } from "./demo.ts";
import { europe } from "./indexes.ts";
import { hide, toFirstColumn } from "./tables.ts";
import { staging } from "./tools.ts";
import { dialogBox, type Shot, type Stage, unfocus } from "./stage.ts";

// acme-prod at the level that lets an AI client read, and asks before each write.
function approving(config: Config): Config {
  return {
    ...config,
    connections: config.connections.map((c) =>
      c.name === "acme-prod" ? { ...c, mcp: "approveWrites" } : c,
    ),
  };
}

// What a person might have asked their agent for: the noisy monitors of one customer paused.
const PAUSE = `UPDATE app.monitors
SET paused = true
WHERE account_id = 1
  AND id IN (SELECT monitor_id FROM app.incidents
             WHERE resolved_at IS NULL AND severity = 'minor');`;

async function asked(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod", "app");
  await stage.table("app", "monitors");
  // Its answer is never waited for: the instance ends while the write is still waiting.
  stage
    .mcp("execute", { connection: "acme-prod", sql: PAUSE }, "my-agent/1.0")
    .catch(() => undefined);
  const notice = page.getByRole("complementary", { name: "AI writes" });
  // The request is of this moment, on the app's clock, so the window's is brought to it: it counts down to its end.
  await page.clock.setFixedTime(new Date(Date.now() + 2000));
  await notice.getByRole("button", { name: "Review" }).click();
  const dialog = openDialog(page, "AI writes");
  await dialog.getByLabel("What will run").waitFor();
  await dialog
    .getByRole("button", { name: "Approve and run" })
    .and(page.locator(":enabled"))
    .waitFor();
  await unfocus(page);
}

const row = (page: Page, name: string) => page.getByRole("row").filter({ hasText: name });

// Three people of Hartwell Freight given another role in the region's database, and committed.
async function committedRoles(stage: Stage, sidebar: boolean) {
  const { page } = stage;
  await stage.workspace("acme-eu", "app");
  await stage.table("app", "users");
  if (!sidebar) await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await page.getByRole("textbox", { name: "WHERE" }).fill("account_id = 1");
  await page.getByRole("button", { name: "Apply", exact: true }).click();
  await page.locator(".pager-range").getByText("of 6").waitFor();
  await hide(page, "account_id", "created_at");
  for (const [name, from, to] of [
    ["Tobias Engel", "viewer", "admin"],
    ["Nadia Devereux", "viewer", "member"],
    ["Viktor Thackeray", "admin", "viewer"],
  ] as const) {
    await row(page, name).getByText(from, { exact: true }).click({ button: "right" });
    await page.getByRole("menuitem", { name: "Edit value…" }).click();
    const viewer = page.locator("wa-drawer.cell-viewer");
    await viewer.getByRole("textbox").fill(to);
    await viewer.getByRole("button", { name: "Save" }).click();
    await row(page, name).getByText(to, { exact: true }).waitFor();
  }
  await pendingBar(page).getByRole("button", { name: "Commit", exact: true }).click();
  const last = page.getByRole("region", { name: "Last commit" });
  await last.getByRole("button", { name: "Undo commit" }).waitFor();
  await toFirstColumn(page);
  return last;
}

const rolesBack = () =>
  asSuperuser(
    "acme_eu",
    `UPDATE app.users SET role = CASE id WHEN 2609 THEN 'admin' ELSE 'viewer' END::app.user_role WHERE id IN (495, 527, 2609)`,
  );

// app.monitors' interval made a bigint, which rewrites the table, with what that blocks beside its statement.
async function blocking(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod", "app");
  await stage.table("app", "check_rollups");
  await page.getByRole("tab", { name: "Structure" }).click();
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await page.getByRole("button", { name: "Edit column checks" }).click();
  const drawer = page.locator("wa-drawer[open]");
  await drawer.getByRole("textbox", { name: "Type" }).fill("bigint");
  await drawer.getByRole("button", { name: "Save column" }).click();
  await drawer.waitFor({ state: "hidden" });
  await page
    .getByRole("group", { name: "Sections" })
    .getByRole("button", { name: /^Columns/ })
    .click();
  const bar = structureBar(page);
  await bar.getByRole("button", { name: /^blocks reads and writes/ }).click();
  await bar.getByLabel("Statements of the pending structure changes").waitFor();
  await unfocus(page);
  return bar;
}

// What uses app.monitors, on its Structure tab.
async function usedBy(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod", "app");
  await stage.table("app", "monitors");
  await page.getByRole("tab", { name: "Structure" }).click();
  await page
    .getByRole("group", { name: "Sections" })
    .getByRole("button", { name: "Used by", exact: true })
    .click();
  const used = page.getByRole("region", { name: "Used by", exact: true });
  await used.getByText(/^\d+ found$/).waitFor();
  await unfocus(page);
  return used;
}

// Staging's plan for three tables, a customer's people and monitors, with what each column of the monitors gets.
async function testData(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-staging", "app");
  await connectionMenu(page, "Generate test data…");
  await page.waitForURL(/\/test-data\//);
  const tables = page.getByRole("list", { name: "Tables to fill" });
  await tables.waitFor();
  await page.getByRole("button", { name: "Check none", exact: true }).click();
  for (const [table, rows] of [
    ["accounts", "200"],
    ["users", "1000"],
    ["monitors", "2500"],
  ] as const) {
    await tables.getByRole("checkbox", { name: `Fill ${table}` }).press("Space");
    await page.getByRole("spinbutton", { name: `Rows to add to ${table}` }).fill(rows);
  }
  await page.getByRole("textbox", { name: "Seed" }).fill("acme");
  await page.getByRole("button", { name: "Show columns of monitors" }).click();
  const plan = page.getByRole("group", { name: "Plan of monitors" });
  await plan.getByRole("list", { name: "Samples of url" }).waitFor();
  await monitorsAtTop(page);
}

async function monitorsAtTop(page: Page) {
  await page
    .getByRole("list", { name: "Tables to fill" })
    .getByRole("listitem")
    .filter({ has: page.getByRole("checkbox", { name: "Fill monitors" }) })
    .evaluate((item) => item.scrollIntoView({ block: "start" }));
  await unfocus(page);
}

// What dropping a column of the daily checks does to each thing that uses it, from the pending bar.
async function broken(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod", "app");
  await stage.table("app", "check_rollups");
  await page.getByRole("tab", { name: "Structure" }).click();
  await page.getByRole("button", { name: "Drop column day" }).click();
  await page.getByRole("button", { name: /^used by \d+: check_rollups\.day$/ }).click();
  await page.getByRole("heading", { name: "What these changes touch" }).waitFor();
  await unfocus(page);
}

// The graph of what uses app.monitors and what it uses, read one step further on the side that uses it.
async function graph(stage: Stage) {
  const { page } = stage;
  await usedBy(stage);
  await page.getByRole("button", { name: /^Graph of what uses monitors/ }).click();
  await page.waitForURL(/\/uses\/\d+\/app\/monitors$/);
  await page
    .getByRole("group", { name: "What uses table app.monitors, and what it uses" })
    .locator(".dg-node")
    .first()
    .waitFor();
  await unfocus(page);
}

export const shots: Shot[] = [
  {
    name: "dependency-graph-window",
    viewport: { width: 1280, height: 720 },
    scene: graph,
  },
  {
    name: "dependency-graph",
    viewport: { width: 1024, height: 720 },
    scene: graph,
  },
  {
    name: "change-breaks",
    viewport: { width: 1000, height: 1020 },
    scene: broken,
    clip: structureBar,
  },
  {
    name: "ai-approve-window",
    viewport: { width: 1280, height: 720 },
    config: approving,
    watching: true,
    scene: asked,
  },
  {
    name: "ai-approve",
    viewport: { width: 896, height: 900 },
    config: approving,
    watching: true,
    scene: asked,
    clip: dialogBox,
  },
  {
    name: "undo-commit-window",
    viewport: { width: 1280, height: 560 },
    config: europe,
    scene: async (stage) => {
      await committedRoles(stage, true);
      await unfocus(stage.page);
    },
    after: rolesBack,
  },
  {
    name: "undo-commit",
    viewport: { width: 1024, height: 520 },
    config: europe,
    scene: async (stage) => {
      await committedRoles(stage, false);
      await unfocus(stage.page);
    },
    after: rolesBack,
  },
  {
    name: "table-impact-window",
    viewport: { width: 1280, height: 802 },
    scene: async (stage) => {
      await blocking(stage);
    },
  },
  {
    name: "table-impact-apply",
    viewport: { width: 1024, height: 900 },
    scene: async (stage) => {
      const bar = await blocking(stage);
      await bar.getByRole("button", { name: "Apply", exact: true }).click();
      await stage.page
        .locator("wa-dialog[open]")
        .getByRole("list", { name: "What blocks the table" })
        .waitFor();
      await unfocus(stage.page);
    },
    clip: dialogBox,
  },
  {
    name: "dependencies-window",
    viewport: { width: 1280, height: 712 },
    scene: async (stage) => {
      await usedBy(stage);
    },
  },
  {
    // The Used by list alone, to its end.
    name: "used-by",
    viewport: { width: 1024, height: 900 },
    scene: async (stage) => {
      await usedBy(stage);
    },
    clip: (page) => page.getByRole("region", { name: "Used by", exact: true }),
    margin: 8,
  },
  {
    // One table's plan, as the docs draw it: the first four columns, each with its generator and samples.
    name: "test-data-plan",
    viewport: { width: 1024, height: 900 },
    config: staging,
    scene: async (stage) => {
      await testData(stage);
      await stage.page.getByRole("button", { name: "Sidebar", exact: true }).click();
      await monitorsAtTop(stage.page);
    },
  },
  {
    name: "test-data-window",
    viewport: { width: 1280, height: 720 },
    config: staging,
    scene: testData,
  },
];
