// The shots of what an AI client may do: the AI clients page's three steps, the MCP server on, the levels of AI
// access a connection is given, and what Claude Code is given to reach it; a chart and a dashboard made by real
// calls to the app's MCP server and still unsaved; and the dialog that makes a login that cannot write, with the
// script it opens. Only the first and third steps name an AI client, since they are about them.
import type { Locator } from "@playwright/test";
import { connectionMenu, openDialog } from "../tests/screens.ts";
import { drag, saved } from "./charts.ts";
import { closeUp } from "./editor.ts";
import { dialogBox, type Shot, type Stage, unfocus } from "./stage.ts";

const connection = "acme-prod";

// The app's own MCP port, which the AI clients page prints with no mark of a custom address.
const MCP_PORT = 7432;

const LOGIN = "Read-only login for AI clients";

// A password of the shape the dialog makes, given in place of the one it makes at random, which the script prints.
const PASSWORD = "Hq7XmR2vKt9LwYp4NcB8sJdF";

function step(page: Stage["page"], number: number) {
  return page.getByRole("region", { name: new RegExp(`^Step ${number}:`) });
}

// Scrolls the page until a step sits where it is wanted. What is over the step can still change its height a moment
// after the page draws, which moves the step: it is scrolled again until two looks in a row find it where the last
// scroll left it.
async function scrolledTo(part: Locator, block: ScrollLogicalPosition) {
  for (let held = 0; held < 2;) {
    const moved = await part.evaluate((el, at) => {
      const before = el.getBoundingClientRect().top;
      el.scrollIntoView({ block: at });
      return Math.abs(el.getBoundingClientRect().top - before) > 0.5;
    }, block);
    held = moved ? 0 : held + 1;
    await part.page().waitForTimeout(250);
  }
}

// The dialog the connection's menu opens on acme-prod, which writes the script that makes a login that cannot write.
async function loginDialog(stage: Stage) {
  await stage.workspace(connection);
  await connectionMenu(stage.page, new RegExp(LOGIN));
  const dialog = openDialog(stage.page, LOGIN);
  await dialog.getByRole("button", { name: "Open the script" }).waitFor();
  return dialog;
}

// A chart as an AI client makes one: create_chart's answer holds its id.
async function chart(stage: Stage, args: object): Promise<string> {
  const made = (await stage.mcp("create_chart", { connection, ...args })) as { id: string };
  return made.id;
}

const usd = { style: "currency", currency: "USD", compact: true };

export const shots: Shot[] = [
  // Step 1, the server on at its own port and asking for the token: its head and its settings, since the step's
  // own box runs on to where the second step's head begins.
  Object.assign(
    closeUp("ai-server", { width: 1024, height: 800 }, 16, async ({ page }) => {
      await page.goto("/settings/mcp");
      const first = step(page, 1);
      await first.getByText(`Serving on localhost:${MCP_PORT}`).waitFor();
      return [first.locator(".step-head"), first.locator(".step-body > .setting-list")];
    }),
    { mcpPort: MCP_PORT },
  ),
  {
    // Step 3 whole, on its first tab: the command that adds dbSelect to Claude Code, which carries the token, and
    // the token under it. The token is the same each run (app.ts). Claude Desktop's tab prints the path of this
    // machine's dbselect binary, so it is never shown.
    name: "ai-client-setup",
    viewport: { width: 1024, height: 800 },
    mcpPort: MCP_PORT,
    clip: (page) => step(page, 3),
    margin: 16,
    scene: async ({ page }) => {
      await page.goto("/settings/mcp");
      const third = step(page, 3);
      await third.getByRole("tab", { name: "Claude Code", selected: true }).waitFor();
      await third.getByRole("textbox", { name: "Token" }).waitFor();
      await scrolledTo(third, "center");
    },
  },
  {
    name: "ai-access",
    // The step whole, with the rest of the page around it out of the clip.
    viewport: { width: 1280, height: 1000 },
    clip: (page) => step(page, 2),
    margin: 16,
    scene: async ({ page }) => {
      await page.goto("/settings/mcp");
      const second = step(page, 2);
      // The connections whose engine's name holds "sql": two PostgreSQL, a read-only MySQL, SQL Server, and
      // SQLite, which between them are at every level and show where read-only is not offered.
      await second.getByLabel("Filter", { exact: true }).fill("sql");
      await second.getByRole("listitem").nth(5).waitFor({ state: "detached" });
      await unfocus(page);
      // The step ends where the third begins, which names AI clients: the page is scrolled until the step's end
      // is the window's, so the clip's margin has nothing under it to take in.
      await scrolledTo(second, "end");
    },
  },
  {
    name: "ai-chart",
    // The sidebar's list of charts ends on a row.
    viewport: { width: 1280, height: 803 },
    scene: async (stage) => {
      const { page } = stage;
      await chart(stage, {
        title: "What caused the September spike",
        sql: `SELECT cause,
       count(*) FILTER (WHERE started_at >= date '2026-09-07') AS "Sep 7 to 27",
       count(*) FILTER (WHERE started_at < date '2026-09-07') AS "three weeks before"
FROM app.incidents
WHERE started_at >= date '2026-08-17' AND started_at < date '2026-09-28'
GROUP BY cause
ORDER BY 2 DESC
LIMIT 8`,
        type: "bar",
        x: "cause",
        y: ["Sep 7 to 27", "three weeks before"],
        horizontal: true,
      });
      await stage.workspace(connection);
      await saved(stage, "Charts", /What caused the September spike/);
      await page.locator("wa-chart canvas").waitFor();
    },
  },
  {
    name: "ai-dashboard",
    // Two rows of tiles with the room over them under them, and the sidebar's list ending on a row.
    viewport: { width: 1280, height: 868 },
    scene: async (stage) => {
      const { page } = stage;
      const tiles = [
        {
          size: "wide",
          chart_id: await chart(stage, {
            title: "Payments that failed, by month",
            sql: `SELECT to_char(date_trunc('month', processed_at), 'Mon') AS month,
       count(*) FILTER (WHERE status = 'failed')::float / count(*) AS failed
FROM billing.payments
WHERE processed_at >= date '2026-01-01'
GROUP BY date_trunc('month', processed_at)
ORDER BY date_trunc('month', processed_at)`,
            type: "line",
            x: "month",
            y: ["failed"],
            columns: [{ column: "failed", format: { style: "percent", decimals: 0 } }],
            left_axis: { min: 0 },
          }),
        },
        {
          size: "wide",
          chart_id: await chart(stage, {
            title: "Payments by method",
            sql: `SELECT method, count(*) AS payments
FROM billing.payments
GROUP BY method
ORDER BY payments DESC`,
            type: "doughnut",
            x: "method",
            y: ["payments"],
          }),
        },
        {
          size: "wide",
          chart_id: await chart(stage, {
            title: "Largest overdue balances",
            sql: `SELECT a.name AS account, sum(i.amount_cents) / 100 AS owed
FROM billing.invoices i
JOIN app.accounts a ON a.id = i.account_id
WHERE i.status = 'overdue'
GROUP BY a.id
ORDER BY owed DESC
LIMIT 5`,
            type: "bar",
            x: "account",
            y: ["owed"],
            horizontal: true,
            columns: [{ column: "owed", format: usd }],
          }),
        },
        {
          size: "wide",
          chart_id: await chart(stage, {
            title: "Overdue invoices by month due",
            sql: `SELECT to_char(date_trunc('month', due_at), 'Mon') AS month, count(*) AS invoices
FROM billing.invoices
WHERE status = 'overdue' AND due_at >= date '2026-01-01'
GROUP BY date_trunc('month', due_at)
ORDER BY date_trunc('month', due_at)`,
            type: "bar",
            x: "month",
            y: ["invoices"],
          }),
        },
      ];
      await stage.mcp("create_dashboard", { connection, title: "Billing health", tiles });
      await stage.workspace(connection);
      await saved(stage, "Dashboards", /Billing health/);
      await page.locator("article.tile wa-chart canvas").nth(3).waitFor();
    },
  },
  {
    // The dialog as it opens: the login's name, its password made at random and hidden, and the access its AI
    // clients are given.
    name: "ai-login-dialog",
    viewport: { width: 1024, height: 720 },
    clip: dialogBox,
    scene: async (stage) => {
      await loginDialog(stage);
      await unfocus(stage.page);
    },
  },
  {
    name: "ai-login",
    // The window's top, down to the divider under the script: the result pane under it has nothing, since the
    // script is never run.
    viewport: { width: 1280, height: 800 },
    clip: { x: 0, y: 0, width: 1280, height: 400 },
    scene: async (stage) => {
      const { page } = stage;
      const dialog = await loginDialog(stage);
      await dialog.getByLabel("Password", { exact: true }).fill(PASSWORD);
      await dialog.getByRole("button", { name: "Open the script" }).click();
      await page.locator(".cm-content").getByText("CREATE ROLE").waitFor();
      await page.locator("wa-toast-item").waitFor({ state: "detached" });
      const panel = page.locator("wa-split-panel.query-split");
      const divider = panel.locator("[part~='divider']");
      const from = (await divider.boundingBox())!.y;
      await drag(page, divider, 0, 398 - from);
      await unfocus(page);
    },
  },
];
