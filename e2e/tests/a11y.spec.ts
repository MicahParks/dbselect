import { expect, test } from "@playwright/test";

import {
  addColumn,
  advancedSettings,
  answerLicense,
  askReporting,
  chooseFile,
  connect,
  connectionMenu,
  connectionSwitch,
  discardPending,
  expectAccessible,
  flip,
  lockChain,
  moreOptions,
  openDialog,
  openSupport,
  openDependency,
  openTable,
  pendingBar,
  pick,
  pickColor,
  runQuery,
  serverActivity,
  stageEdit,
  structureBar,
  withSchemas,
} from "./helpers";
import { answerApprovals } from "./mcp";

// Each settings page is named in the list as its own heading names it.
const settingsPages = ["General", "Snippets", "AI clients", "Folder", "Privacy", "Config file"];

for (const colorScheme of ["light", "dark"] as const) {
  test.describe(`in the ${colorScheme} scheme`, () => {
    test.use({ colorScheme });

    test("the connect screen and the license dialog", async ({ page }) => {
      await page.goto("/connect");
      await expect(page.getByRole("heading", { name: "Connect to a database" })).toBeVisible();
      await expectAccessible(page, "the connect screen");

      await page.getByRole("button", { name: "License", exact: true }).click();
      await expect(page.getByRole("dialog")).toBeVisible();
      await expectAccessible(page, "the license dialog");

      // A license's text scrolls inside its fold.
      const text = page.locator("wa-dialog[open] wa-details.license-text").first();
      await text.click();
      await expect(text.getByRole("heading", { name: "Acceptance" })).toBeVisible();
      await expectAccessible(page, "a license's text");
    });

    test("the license dialog's key card and its Buy button", async ({ page }) => {
      await answerLicense(page, { state: "LICENSE_STATE_NONCOMMERCIAL" });
      await page.goto("/connect");
      await page.getByRole("button", { name: "License", exact: true }).click();
      const dialog = page.locator("wa-dialog[open]");
      await dialog.getByRole("radio", { name: /^License key/ }).click();
      await expect(dialog.getByRole("link", { name: "Buy a license key" })).toBeVisible();
      await expectAccessible(page, "the license dialog with License key chosen");
    });

    test("the reporting screen and the support form", async ({ page }) => {
      await askReporting(page);
      await page.goto("/connect");
      const asked = openDialog(page, "Crash reports, usage, and updates");
      await asked.getByText("Exactly what is sent").click();
      await expect(asked.getByText(/^Neither carries your license key/)).toBeVisible();
      await expectAccessible(page, "the reporting screen");
      await page.keyboard.press("Escape");
      await expect(asked).toHaveCount(0);

      const form = await openSupport(page, "Report a bug");
      await form.getByText("Show the log").click();
      await expect(form.getByLabel("The log")).toBeVisible();
      await expectAccessible(page, "the support form");
    });

    test("the docs, their capability table, and their search", async ({ page }) => {
      await page.goto("/docs/capabilities");
      await expect(page.getByRole("heading", { level: 1, name: "Capabilities" })).toBeVisible();
      await expectAccessible(page, "the capabilities page");

      await page.goto("/docs/ai-clients");
      await expect(page.getByRole("heading", { level: 1, name: "AI clients" })).toBeVisible();
      await expectAccessible(page, "a docs page whose code scrolls sideways");

      await page.goto("/docs/sql-editor");
      await expect(page.getByRole("heading", { level: 1, name: "SQL editor" })).toBeVisible();
      await expectAccessible(page, "a docs page");

      await page.keyboard.press("Control+k");
      await page.getByRole("combobox", { name: "Search the docs" }).fill("commit");
      await expect(page.getByRole("option").first()).toBeVisible();
      await expectAccessible(page, "the docs' search");
    });

    test("the connection form", async ({ page }) => {
      await page.goto("/connect/new");
      await expect(page.getByRole("heading", { name: "New connection" })).toBeVisible();
      await expectAccessible(page, "the connection form");

      await page.goto("/connect");
      await page
        .getByRole("button", { name: /^More for / })
        .first()
        .click();
      await expect(page.getByRole("menuitem", { name: "Duplicate" })).toBeVisible();
      await expectAccessible(page, "a saved connection's menu");
    });

    test("a connection's color and its confirm before a write", async ({ page }) => {
      await page.goto("/connect/new");
      await moreOptions(page);
      await flip(page, "Confirm writes");
      await pickColor(page, "Yellow");
      await expectAccessible(page, "the connection form's color and Confirm writes");

      // A color is read under black or under white: one of each.
      for (const color of ["Yellow", "Red"]) {
        await connect(page, { confirmWrites: true, color });
        await connectionSwitch(page).click();
        await expect(page.getByRole("menuitem", { name: "Disconnect" })).toBeVisible();
        await expectAccessible(page, `the top bar and the open connections in ${color}`);
        await page.keyboard.press("Escape");
        await expect(page.getByRole("menuitem", { name: "Disconnect" })).toBeHidden();
      }

      await runQuery(page, "DELETE FROM e2e.scratch WHERE false");
      const ask = openDialog(page, "Run 1 statement that may write");
      await expect(ask.getByRole("button", { name: "Run it" })).toBeVisible();
      await expectAccessible(page, "the confirm before a write");
      await ask.getByRole("button", { name: "Cancel" }).click();
      await expect(ask).toHaveCount(0);
    });

    test("the writes AI clients ask for, waiting and decided", async ({ page }) => {
      const at = (minutes: number) => new Date(Date.now() + minutes * 60_000).toISOString();
      const asked = {
        kind: "APPROVAL_KIND_STATEMENTS",
        connection: "prod",
        engine: "ENGINE_POSTGRESQL",
        host: "db.example.com",
        database: "shop",
        username: "app",
        client: "robot 2.1",
        createTime: at(-1),
        expireTime: at(4),
      };
      const decided = { ...asked, decideTime: at(0) };
      await answerApprovals(page, [
        { ...asked, id: "5", state: "APPROVAL_STATE_WAITING", text: "DELETE FROM b -- \u202eall" },
        { ...asked, id: "4", state: "APPROVAL_STATE_WAITING", text: "UPDATE a SET b = 1" },
        {
          ...decided,
          id: "3",
          state: "APPROVAL_STATE_FAILED",
          text: "SELECT 1; SELECT x",
          outcomes: [
            { statement: 1, command: "SELECT 1" },
            { statement: 2, error: "no such column" },
          ],
        },
        { ...decided, id: "2", state: "APPROVAL_STATE_EXPIRED", text: "DROP TABLE a" },
        {
          ...decided,
          id: "1",
          state: "APPROVAL_STATE_REFUSED",
          text: "DROP TABLE b",
          reason: "no",
        },
      ]);
      await page.goto("/connect");
      const notice = page.getByRole("complementary", { name: "AI writes" });
      await expect(notice).toContainText("2 AI writes waiting");
      await expectAccessible(page, "the notice of an AI client's write");
      await notice.getByRole("button", { name: "Review" }).click();
      const dialog = openDialog(page, "AI writes");
      await dialog
        .getByRole("list", { name: "Waiting AI writes" })
        .getByRole("button", { name: /DELETE/ })
        .click();
      await expect(dialog.getByRole("button", { name: "Approve and run" })).toBeEnabled();
      await expectAccessible(page, "an AI client's write that waits");
      await dialog.getByRole("tab", { name: "Decided" }).click();
      await dialog.locator("wa-details").first().click();
      await expect(dialog.getByText("no such column")).toBeVisible();
      await expectAccessible(page, "the AI writes that were decided");
      await page.setViewportSize({ width: 390, height: 780 });
      await dialog.getByRole("tab", { name: /^Waiting/ }).click();
      await expect(dialog.getByRole("list", { name: "Waiting AI writes" })).toBeVisible();
      await expectAccessible(page, "the AI writes that wait, on a narrow window");
    });

    // A test a page, since a tier is as long as its longest test.
    for (const name of settingsPages) {
      test(`the ${name} settings`, async ({ page }) => {
        await page.goto("/settings");
        await page.getByRole("link", { name, exact: true }).click();
        await expect(page.getByRole("heading", { name, exact: true })).toBeVisible();
        if (name === "General") {
          // The fold of what is seldom changed is scanned open, with something typed and not saved.
          await advancedSettings(page);
          await page.getByRole("textbox", { name: "Shutdown timeout" }).fill("soon");
          await page.getByRole("button", { name: "Save", exact: true }).click();
          await expect(page.getByText(/^Shutdown timeout must be a duration/)).toBeVisible();
        }
        await expectAccessible(page, `the ${name} settings`);
        if (name === "Snippets") {
          await page.getByRole("button", { name: "New snippet" }).click();
          const drawer = page.locator("wa-drawer[open]");
          await drawer.getByRole("textbox", { name: "Letters" }).fill("two words");
          await expect(drawer.getByText(/^Letters, digits, and _ only/)).toBeVisible();
          await expectAccessible(page, "a snippet's drawer");
        }
        if (name === "Config file") {
          // Reading a file changes nothing, so this is safe on the server every spec shares.
          await page.locator("wa-file-input input[type=file]").setInputFiles({
            name: "dbselect-config.json",
            mimeType: "application/json",
            buffer: Buffer.from(
              JSON.stringify({
                poolSize: 2,
                connections: [{ name: "from-a-file", url: "postgres://h/d" }],
              }),
            ),
          });
          await expect(page.getByRole("checkbox", { name: /from-a-file/ })).toBeVisible();
          await expectAccessible(page, "an import's choices");
        }
      });
    }

    // The workspace's scans are two tests, since a tier is as long as its longest test: eleven scans in one
    // took 30 s alone and 47 s on a busy machine (2026-11-27).
    test("a query's results, a table's rows, and a value in the cell viewer", async ({ page }) => {
      test.slow();
      await connect(page);
      await runQuery(page, "SELECT id, name, active FROM e2e.customers ORDER BY id LIMIT 3");
      await expect(page.getByText("SELECT 3")).toBeVisible();
      await expectAccessible(page, "a query's results");

      await page.getByRole("radio", { name: "Chart" }).click();
      await expect(page.locator("wa-chart canvas")).toBeVisible();
      await expectAccessible(page, "a result's chart");

      await openTable(page, "e2e", "customers");
      await expect(page.getByText("customer_001")).toBeVisible();
      await expectAccessible(page, "a table's rows");

      // Pending changes, which nothing here commits: an edited cell, a deleted row, a new row, and their SQL.
      await stageEdit(page, "customer_001", "renamed");
      await page.getByText("customer_002", { exact: true }).click({ button: "right" });
      await page.getByRole("menuitem", { name: "Delete row" }).click();
      await page.getByRole("button", { name: "Insert", exact: true }).click();
      await page.getByRole("button", { name: "Insert row" }).click();
      const bar = pendingBar(page);
      await bar.getByRole("button", { name: "SQL" }).click();
      await expect(bar.getByLabel("Statements of the pending changes")).toContainText(
        "DELETE FROM",
      );
      await expectAccessible(page, "a table's pending changes");
      await discardPending(page, bar);

      // A file's columns and first rows, which nothing here imports.
      await page.getByRole("button", { name: "Import", exact: true }).click();
      const dialog = page.locator("wa-dialog[open]");
      await dialog.locator("wa-file-input input[type=file]").setInputFiles({
        name: "customers.csv",
        mimeType: "text/csv",
        buffer: Buffer.from("name,email,note\nscanned,scanned@example.com,\n"),
      });
      await expect(dialog.getByRole("cell", { name: "scanned@example.com" }).last()).toBeVisible();
      await expectAccessible(page, "the import dialog");
      await dialog.getByRole("button", { name: "Cancel" }).click();
      await expect(dialog).not.toBeVisible();

      // A JSON value read and then edited into one that is not JSON, which nothing here saves.
      await openTable(page, "e2e", "documents");
      await page
        .getByRole("row")
        .filter({ hasText: "to-read" })
        .getByText("9007199254740993")
        .click();
      const viewer = page.locator("wa-drawer.cell-viewer");
      const value = viewer.getByRole("textbox", { name: "doc" });
      await expect(value).toContainText('"id": 9007199254740993,');
      await expectAccessible(page, "a JSON value in the cell viewer");
      await viewer.getByRole("button", { name: "Edit" }).click();
      await value.click();
      await page.keyboard.press("ControlOrMeta+End");
      await page.keyboard.press("Backspace");
      await expect(viewer.getByText(/^Line 1, column/)).toBeVisible();
      await expectAccessible(page, "a JSON value being edited");
      await viewer.getByRole("button", { name: "Cancel" }).click();
      await page.keyboard.press("Escape");
      await expect(viewer).not.toBeVisible();
    });

    test("a plan as a tree, as a flame graph, and beside an earlier plan", async ({ page }) => {
      await connect(page);
      const explain = async (sql: string) => {
        await runQuery(page, `EXPLAIN (ANALYZE, BUFFERS) ${sql}`);
        await expect(page.locator(".plan-view").getByText(/execution [\d.,]+ ms/)).toBeVisible();
      };
      // A sort with too little memory, so the plan carries a warning's mark and its count.
      await runQuery(page, "SET work_mem = '64kB'");
      await expect(page.getByText("SET", { exact: true }).first()).toBeVisible();
      await explain("SELECT g FROM generate_series(1, 20000) AS g ORDER BY g DESC");
      const plan = page.locator(".plan-view");
      await expect(plan.getByText("2 spills", { exact: true })).toBeVisible();
      await plan.getByText("What these numbers count").click();
      await expectAccessible(page, "a plan's tree");

      await plan.getByRole("radio", { name: "Flame graph" }).click();
      const cells = plan
        .getByRole("tree", { name: "Flame graph of the plan" })
        .getByRole("treeitem");
      await cells.first().focus();
      await expectAccessible(page, "a plan's flame graph");
      await page.keyboard.press("ArrowDown");
      await page.keyboard.press("Enter");
      await expect(plan.getByRole("button", { name: "Whole plan" })).toBeVisible();
      await expectAccessible(page, "a flame graph zoomed to a step");

      await explain("SELECT g FROM generate_series(1, 2000) AS g ORDER BY g DESC LIMIT 5");
      await plan.getByRole("button", { name: "Compare" }).click();
      await page.getByRole("menuitemcheckbox").first().click();
      await expect(plan.getByRole("table", { name: "Plan comparison" })).toBeVisible();
      await expectAccessible(page, "a plan beside an earlier one");
    });

    test("a conversion's plan and its proof", async ({ page }) => {
      const plans = `
        CREATE TABLE SRC.plans (id integer GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, name text NOT NULL);
        INSERT INTO SRC.plans (name) VALUES ('free'), ('team');`;
      await withSchemas(plans, async (source, target) => {
        await connect(page);
        await connectionMenu(page, "Convert a database…");
        await page.waitForURL(/\/convert/);
        await pick(page, "Target schema", target);
        await pick(page, "Source schema", source);
        await page.getByRole("button", { name: "Show columns of plans" }).click();
        await expect(page.getByRole("group", { name: "Plan of plans" })).toBeVisible();
        await expectAccessible(page, "a conversion's plan");

        const bar = page.getByRole("region", { name: "What is converted" });
        await bar.getByRole("button", { name: "Check the values" }).click();
        await bar.getByRole("button", { name: "Convert 1 table" }).click();
        await expect(page.getByRole("heading", { name: "Every row arrived" })).toBeVisible();
        await expectAccessible(page, "a conversion's proof");
      });
    });

    test("a plan of test data, its last question, and what was filled", async ({ page }) => {
      const plans = `
        CREATE TABLE SRC.plans (id integer PRIMARY KEY, name text NOT NULL, seats integer);
        INSERT INTO SRC.plans VALUES (1, 'free', 1);`;
      await withSchemas(plans, async (schema) => {
        await connect(page);
        await openTable(page, schema, "plans");
        await page.getByRole("button", { name: "Table actions" }).click();
        await page.getByRole("menuitem", { name: "Generate test data…" }).click();
        await expect(page.getByRole("list", { name: "Samples of seats" })).toBeVisible();
        await page.getByRole("button", { name: "Settings of seats" }).click();
        await page.getByRole("button", { name: "Sample rows of plans" }).click();
        await expectAccessible(page, "a plan of test data");

        await page.getByRole("button", { name: "Fill 1 table…" }).click();
        const ask = page.locator("wa-dialog[open]");
        const name = ask.getByRole("textbox", { name: /^Type dbselect/ });
        await name.fill("dbselect");
        await expectAccessible(page, "the question before a fill");
        await ask.getByRole("button", { name: "Fill 1 table" }).click();
        await expect(page.getByRole("heading", { name: "Filled 1 table" })).toBeVisible();
        await expectAccessible(page, "what a fill added");
      });
    });

    test("a table's structure, a new table, and the activity view", async ({ page }) => {
      test.slow();
      await connect(page);
      const dialog = page.locator("wa-dialog[open]");
      await openTable(page, "e2e", "customers");
      await page.getByRole("tab", { name: "Structure" }).click();
      await expect(page.getByRole("heading", { name: /Columns/ })).toBeVisible();
      const used = page.getByRole("region", { name: "Used by", exact: true });
      await page.getByRole("button", { name: "Used by… for column id" }).click();
      await openDependency(used.getByRole("treeitem").first());
      await expect(used.locator("pre")).toBeVisible();
      await expectAccessible(page, "a table's structure");

      // Pending structure changes, which nothing here applies, and the forms that make them.
      await addColumn(page, "extra", "text");
      await page.getByRole("button", { name: "Drop column note" }).click();
      const structure = structureBar(page);
      await structure.getByRole("button", { name: "SQL" }).click();
      await expect(
        structure.getByLabel("Statements of the pending structure changes"),
      ).toContainText("DROP COLUMN");
      await expectAccessible(page, "a table's pending structure changes");
      await page.getByRole("button", { name: "Edit column name" }).click();
      await expect(
        page.locator("wa-drawer[open]").getByRole("textbox", { name: "Type" }),
      ).toBeVisible();
      // What is behind a modal is inert, and axe takes a select there for one with no label.
      await expectAccessible(page, "the column drawer", "wa-drawer[open]");
      await page.locator("wa-drawer[open]").getByRole("button", { name: "Cancel" }).click();
      await page.getByRole("button", { name: "Add key" }).click();
      await expect(dialog.getByRole("radiogroup", { name: "Kind" })).toBeVisible();
      await expectAccessible(page, "the key dialog", "wa-dialog[open]");
      await dialog.getByRole("button", { name: "Cancel" }).click();
      await discardPending(page, structure);
      await page.getByRole("button", { name: "New table" }).click();
      await dialog.getByRole("textbox", { name: "Table name" }).fill("scanned");
      await expect(dialog.getByLabel("Statement")).toContainText("CREATE TABLE");
      await expectAccessible(page, "the new table dialog", "wa-dialog[open]");
      await dialog.getByRole("button", { name: "Columns from a file" }).click();
      await chooseFile(page, "scanned.csv", "id,label\n1,one\n");
      await expect(dialog.getByRole("cell", { name: "one" })).toBeVisible();
      await expectAccessible(page, "the new table dialog, from a file", "wa-dialog[open]");
      await dialog.getByRole("button", { name: "Cancel" }).click();
      await expect(dialog).not.toBeVisible();

      // The view is scanned with a lock chain in it, so a waiter's links and a blocker's count are too.
      const chain = await lockChain();
      try {
        await serverActivity(page);
        await expect(
          page.getByRole("button", { name: `Show session ${chain.waiter}` }),
        ).toBeVisible();
        // Refreshing is paused so no row changes under axe.
        await page.getByRole("button", { name: "Pause auto-refresh" }).click();
        await expectAccessible(page, "the activity view");
      } finally {
        await chain.release();
      }

      // The compose PostgreSQL has no pg_cron, which the view says with the statement that installs it.
      await connectionMenu(page, "Scheduled jobs");
      await expect(page.getByRole("heading", { name: "No scheduled jobs here" })).toBeVisible();
      await expectAccessible(page, "the scheduled jobs view");
    });
  });
}
