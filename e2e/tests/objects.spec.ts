import { expect, test } from "@playwright/test";

import {
  connect,
  expectAccessible,
  openSchema,
  openTable,
  postgres,
  structureBar,
  toast,
  toastGone,
  typeSql,
} from "./helpers";

// The schema editor's comments, a view's query, triggers, and a sequence, on PostgreSQL. The spec makes its own
// objects in schema e2e, so it reads nothing another spec changes.
const setup = [
  "DROP VIEW IF EXISTS e2e.e2e_obj_v",
  "DROP TABLE IF EXISTS e2e.e2e_obj, e2e.e2e_obj_log",
  "DROP SEQUENCE IF EXISTS e2e.e2e_obj_seq",
  "DROP FUNCTION IF EXISTS e2e.e2e_obj_logged()",
  "CREATE TABLE e2e.e2e_obj (id int PRIMARY KEY, note text)",
  "CREATE TABLE e2e.e2e_obj_log (note text)",
  "CREATE VIEW e2e.e2e_obj_v AS SELECT id, note FROM e2e.e2e_obj",
  "CREATE SEQUENCE e2e.e2e_obj_seq",
  "CREATE FUNCTION e2e.e2e_obj_logged() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO e2e.e2e_obj_log VALUES (NEW.note); RETURN NEW; END$$",
];

test.describe.configure({ mode: "serial" });

test.beforeAll(async () => {
  await postgres(...setup);
});

test.beforeEach(async ({ page }) => {
  await connect(page);
});

// Axe scans a tab's panel alone, which these screens draw. The shell around it is a11y.spec.ts's: its catalog's
// badges, measured here, read 4.29:1 one run in some.
const panel = ".structure-tab";

test("sets a table's and a column's comment, and adds, disables, and drops a trigger", async ({
  page,
}) => {
  await openTable(page, "e2e", "e2e_obj");
  await page.getByRole("tab", { name: "Structure" }).click();
  const bar = structureBar(page);
  const dialog = page.locator("wa-dialog[open]");
  const drawer = page.locator("wa-drawer[open]");
  const apply = () => bar.getByRole("button", { name: "Apply", exact: true }).click();

  await page.getByRole("button", { name: "Edit comment" }).click();
  await dialog.getByRole("textbox", { name: "Comment" }).fill("who said what");
  await dialog.getByRole("button", { name: "Save comment" }).click();
  await expect(page.getByText("The comment will be")).toBeVisible();

  await page.getByRole("button", { name: "Edit column note" }).click();
  await drawer.getByRole("textbox", { name: "Comment" }).fill("what they said");
  await drawer.getByRole("button", { name: "Save column" }).click();

  // Add trigger starts from the engine's own template, which the editor replaces.
  await page.getByRole("button", { name: "Add trigger" }).click();
  await expect(drawer.locator(".cm-content")).toContainText("EXECUTE FUNCTION");
  await typeSql(
    page,
    drawer,
    "CREATE TRIGGER e2e_obj_trg AFTER INSERT ON e2e.e2e_obj FOR EACH ROW EXECUTE FUNCTION e2e.e2e_obj_logged()",
  );
  await drawer.getByRole("button", { name: "Add trigger" }).click();
  await expect(drawer).not.toBeVisible();

  await expect(bar.getByText("3 pending changes", { exact: true })).toBeVisible();
  await expect(bar.getByText("1 column · 1 trigger · 1 comment")).toBeVisible();
  await bar.getByRole("button", { name: "SQL" }).click();
  const sql = bar.getByLabel("Statements of the pending structure changes");
  for (const statement of [
    "CREATE TRIGGER e2e_obj_trg",
    `COMMENT ON TABLE "e2e"."e2e_obj" IS 'who said what'`,
    `COMMENT ON COLUMN "e2e"."e2e_obj"."note" IS 'what they said'`,
  ]) {
    await expect(sql).toContainText(statement);
  }
  await expectAccessible(page, "a table's pending comments and trigger", panel);
  await apply();
  await expect(toast(page, "Applied 3 structure changes")).toBeVisible();
  await expect(bar).not.toBeVisible();
  // The table's header shows the comment too.
  await expect(
    page.getByRole("tabpanel", { name: "Structure" }).getByText("who said what", { exact: true }),
  ).toBeVisible();
  await expect(
    page.getByRole("grid", { name: "Columns" }).getByText("what they said", { exact: true }),
  ).toBeVisible();
  const triggers = page.getByRole("grid", { name: "Triggers" });
  await expect(triggers.getByText("e2e_obj_trg", { exact: true })).toBeVisible();

  await page.getByRole("button", { name: "Disable trigger e2e_obj_trg" }).click();
  await apply();
  await expect(toast(page, "Applied 1 structure change")).toBeVisible();
  await expect(page.getByRole("button", { name: "Enable trigger e2e_obj_trg" })).toBeVisible();

  await toastGone(page, "Applied 1 structure change");
  await page.getByRole("button", { name: "Drop trigger e2e_obj_trg" }).click();
  await apply();
  await expect(dialog.getByText("These changes drop trigger e2e_obj_trg.")).toBeVisible();
  await dialog.getByRole("button", { name: "Apply" }).click();
  await expect(toast(page, "Applied 1 structure change")).toBeVisible();
  await expect(triggers.getByText("e2e_obj_trg", { exact: true })).toHaveCount(0);
});

test("replaces a view's query in the SQL editor", async ({ page }) => {
  await openTable(page, "e2e", "e2e_obj_v");
  await page.getByRole("tab", { name: "Structure" }).click();
  await expect(page.getByText("A view's columns follow its query.")).toBeVisible();
  await page.getByRole("button", { name: "Edit query" }).click();
  const drawer = page.locator("wa-drawer[open]");
  await expect(drawer.locator(".cm-content")).toContainText("FROM e2e.e2e_obj");
  await typeSql(page, drawer, "SELECT id, note FROM e2e.e2e_obj WHERE id > 1");
  await drawer.getByRole("button", { name: "Save query" }).click();
  await expect(page.getByText("The view's query will be replaced with:")).toBeVisible();

  const bar = structureBar(page);
  await bar.getByRole("button", { name: "SQL" }).click();
  await expect(bar.getByLabel("Statements of the pending structure changes")).toContainText(
    `CREATE OR REPLACE VIEW "e2e"."e2e_obj_v" AS`,
  );
  await bar.getByRole("button", { name: "Apply", exact: true }).click();
  await expect(toast(page, "Applied 1 structure change")).toBeVisible();
  await expect(page.locator("pre.ddl").first()).toContainText("WHERE id > 1");
});

test("changes a sequence in a tab of its own", async ({ page }) => {
  const schema = await openSchema(page, "e2e");
  const sequence = schema.getByText("e2e_obj_seq", { exact: true });
  // The tree takes a click on an item it has only just been given as focus alone, a time in a few hundred.
  await expect(async () => {
    if (!(await sequence.isVisible())) {
      await schema.getByText("Sequences", { exact: true }).click();
    }
    await sequence.click({ timeout: 2_000 });
    await page.waitForURL(/\/s\/e2e\/e2e_obj_seq/, { timeout: 2_000 });
  }).toPass();
  await expect(page.getByRole("heading", { name: "Settings" })).toBeVisible();
  await expectAccessible(page, "a sequence's tab", panel);

  await page.getByRole("button", { name: "Edit sequence" }).click();
  const drawer = page.locator("wa-drawer[open]");
  await drawer.getByRole("textbox", { name: "Increment" }).fill("5");
  await drawer.getByRole("textbox", { name: "Restart with" }).fill("100");
  await drawer.getByRole("button", { name: "Save sequence" }).click();

  const bar = page.getByRole("region", { name: "Pending sequence changes" });
  await bar.getByRole("button", { name: "SQL" }).click();
  await expect(bar.getByLabel("Statements of the pending sequence changes")).toContainText(
    `ALTER SEQUENCE "e2e"."e2e_obj_seq" INCREMENT BY 5 RESTART WITH 100`,
  );
  // Closing its tab with the change pending asks first.
  const tabs = page.getByRole("navigation", { name: "Open tabs" });
  await tabs.getByRole("button", { name: "Close e2e.e2e_obj_seq" }).click();
  await expect(
    page.locator("wa-dialog[open]").getByText("1 pending change of this sequence"),
  ).toBeVisible();
  await page.locator("wa-dialog[open]").getByRole("button", { name: "Cancel" }).click();

  await bar.getByRole("button", { name: "Apply", exact: true }).click();
  await expect(toast(page, "Changed e2e.e2e_obj_seq")).toBeVisible();
  await expect(bar).not.toBeVisible();
  await expect(page.locator("pre.ddl")).toContainText("INCREMENT BY 5");
});
