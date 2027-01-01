// The shots of one query that reads several open connections: a shop's customers in PostgreSQL joined with its invoices
// in MySQL, the question before a large table is read, a workbook joined with the live orders, and a nightly dump
// beside the database it was taken of.
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { connectionMenu, openDialog, openFiles } from "../tests/screens.ts";
import { split } from "./charts.ts";
import { POSTGRES } from "./demo.ts";
import { compose } from "./fleet.ts";
import { closeShop, onShop, openShop, shopConnections } from "./shop.ts";
import { dialogBox, type Shot, type Stage, unfocus } from "./stage.ts";

const OWED = `-- Schools on the team plan that still owe us for this autumn
SELECT c.name, c.city, count(*) AS invoices, sum(i.amount) AS owed
FROM shop.customers c
JOIN billing.invoices i ON i.customer_id = c.id
WHERE c.plan = 'team' AND c.email LIKE '%.edu'
  AND i.paid = 0 AND i.issued_on >= '2026-09-01'
GROUP BY c.id, c.name, c.city
ORDER BY owed DESC;`;

// Both connections open, and the query across them.
async function across(stage: Stage) {
  await stage.workspace("shop");
  await stage.workspace("billing");
  await connectionMenu(stage.page, "Query across connections");
}

const plan = (stage: Stage) => stage.page.getByRole("region", { name: "Plan" });

async function planned(stage: Stage, sql: string, says = "2 tables of 2 connections") {
  await stage.query(sql, false);
  await plan(stage).getByText(says).waitFor();
}

async function owed(stage: Stage, editor: number, sidebar: boolean) {
  const { page } = stage;
  await openShop();
  await across(stage);
  if (!sidebar) await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await planned(stage, OWED);
  await stage.run();
  await split(page, editor);
  await unfocus(page);
}

const CREDITED = `SELECT l.sku, count(*) AS credited, sum(n.amount) AS credit
FROM billing.credit_notes n
JOIN shop.order_lines l ON l.order_no = n.order_no
GROUP BY l.sku
ORDER BY credit DESC;`;

async function large(stage: Stage) {
  const { page } = stage;
  await openShop(true);
  await across(stage);
  await planned(stage, CREDITED);
  await page.keyboard.press("ControlOrMeta+Enter");
  await openDialog(page, "Read a large table?").getByText("Nothing has run yet.").waitFor();
  await unfocus(page);
}

// What finance asks about, as its spreadsheet has it: an order's number, and a word from who looked at it.
const REVIEW = `SELECT order_no, (ARRAY['Marta Oyelaran', 'Theo Lindqvist'])[1 + id % 2] AS reviewer,
       round(total * (ARRAY[1, 0.5, 0.25])[1 + id % 3], 2) AS refund,
       (ARRAY['Arrived broken', 'Wrong color', 'Ordered twice', 'Late for term'])[1 + id % 4] AS reason
FROM orders WHERE status <> 'open' AND placed_on >= '2026-09-15' AND id % 167 = 4 ORDER BY id`;

const REFUNDS = `-- Finance's refund list, beside what each order came to
SELECT r.order_no, o.placed_on, o.status, o.total, r.refund, r.reason
FROM refunds.refunds r
JOIN shop.orders o ON o.order_no = r.order_no
ORDER BY r.refund DESC;`;

async function workbook(stage: Stage) {
  const { page, app } = stage;
  await openShop();
  mkdirSync(join(app.dir, "finance"), { recursive: true });
  await stage.workspace("shop");
  await stage.query(REVIEW);
  await page.getByRole("button", { name: "Export" }).click();
  const download = page.waitForEvent("download");
  await page.getByRole("menuitem", { name: /^Download Excel/ }).click();
  await (await download).saveAs(join(app.dir, "finance/refunds.xlsx"));
  await openFiles(page, ["finance/refunds.xlsx"]);
  await page.waitForURL(/\/t\/main\//);
  await connectionMenu(page, "Query across connections");
  await planned(stage, REFUNDS);
  await stage.run();
  await split(page, 300);
  await unfocus(page);
}

const GONE = `-- Customers in last night's dump that are gone today
SELECT old.id, old.name, old.city, old.plan, old.joined_on
FROM nightly.customers old
LEFT JOIN shop.customers now ON now.id = old.id
WHERE now.id IS NULL;`;

async function lost(stage: Stage) {
  const { page, app } = stage;
  await openShop();
  const { username, password } = POSTGRES;
  const dump = await compose(
    "postgres",
    ["pg_dump", "-h", "localhost", "-U", username, "acme_shop"],
    "",
    [`PGPASSWORD=${password}`],
  );
  mkdirSync(join(app.dir, "backups"), { recursive: true });
  writeFileSync(join(app.dir, "backups/nightly.sql"), dump);
  await onShop(
    "DELETE FROM orders WHERE customer_id IN (118, 2604, 5377, 9021)",
    "DELETE FROM customers WHERE id IN (118, 2604, 5377, 9021)",
  );
  await stage.workspace("shop");
  await openFiles(page, ["backups/nightly.sql"]);
  await page.getByText("Whole: it ends as pg_dump ends a dump.").waitFor({ timeout: 60_000 });
  await connectionMenu(page, "Query across connections");
  await planned(stage, GONE);
  await stage.run();
  await split(page, 300);
  await unfocus(page);
}

const shop = { engines: ["mysql"], config: shopConnections, after: closeShop };

export const shots: Shot[] = [
  {
    ...shop,
    name: "query-across-window",
    viewport: { width: 1280, height: 860 },
    scene: (stage) => owed(stage, 412, true),
    pins: {
      connections: (page) =>
        page
          .getByRole("navigation", { name: "Connections" })
          .getByRole("treeitem", { name: /billing/ })
          .first()
          .locator(".engine-mark"),
      names: (page) =>
        page.locator(".query-editor .cm-lineNumbers .cm-gutterElement", { hasText: /^3$/ }),
      sent: (page) => page.getByLabel("Sent to billing"),
      result: (page) => page.locator("wa-data-grid"),
    },
  },
  {
    // The sidebar is shut so that the plan stands beside the query at the docs' width.
    ...shop,
    name: "query-across",
    viewport: { width: 1024, height: 760 },
    scene: (stage) => owed(stage, 412, false),
  },
  {
    ...shop,
    name: "query-across-large",
    viewport: { width: 1024, height: 760 },
    scene: large,
    clip: dialogBox,
  },
  {
    ...shop,
    name: "query-across-file",
    viewport: { width: 1280, height: 720 },
    scene: workbook,
  },
  {
    ...shop,
    name: "query-across-dump",
    viewport: { width: 1280, height: 650 },
    scene: lost,
  },
];
