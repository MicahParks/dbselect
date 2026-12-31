import { expect, type Page, test } from "@playwright/test";

import {
  addColumn,
  checkedChanges,
  connect,
  connectionMenu,
  expectAccessible,
  flip,
  openDialog,
  openTable,
  pick,
  structureBar,
  toast,
  toastGone,
  withSchemas,
} from "./helpers";

// What a structure change locks and rewrites, said before Apply. PostgreSQL rewrites a table to make an integer a
// bigint, and adds a column that takes NULL in its catalog alone. The larger table is past the size under which a
// rewrite is over in a moment.
const tables = `
  CREATE TABLE TGT.orders AS SELECT i AS id, i AS qty, repeat('x', 200) AS note FROM generate_series(1, 60000) i;
  CREATE TABLE TGT.regions AS SELECT i AS id, i AS qty FROM generate_series(1, 12) i;
  CREATE TABLE SRC.orders (id integer, qty bigint, note text, extra text);
  CREATE TABLE SRC.regions (id integer, qty bigint);
  ANALYZE TGT.orders; ANALYZE TGT.regions;`;

const alarm = /^blocks reads and writes · \d+ MB$/;

/** assessed runs what stages a change, and waits until what it locks is known. */
async function assessed(page: Page, stage: () => Promise<void>) {
  const answer = page.waitForResponse(/AssessSchemaChanges/);
  await stage();
  expect((await answer).ok()).toBe(true);
}

async function retype(page: Page, column: string, type: string) {
  await page.getByRole("button", { name: `Edit column ${column}` }).click();
  const drawer = page.locator("wa-drawer[open]");
  await drawer.getByRole("textbox", { name: "Type" }).fill(type);
  await drawer.getByRole("button", { name: "Save column" }).click();
  await expect(drawer).not.toBeVisible();
}

test("a harmless structure change says nothing, and one that rewrites a large table warns before it is applied", async ({
  page,
}) => {
  await withSchemas(tables, async (_, schema) => {
    await connect(page);
    await openTable(page, schema, "orders");
    await page.getByRole("tab", { name: "Structure" }).click();
    const bar = structureBar(page);
    const apply = bar.getByRole("button", { name: "Apply", exact: true });
    const statements = bar.getByLabel("Statements of the pending structure changes");
    const warned = page.locator("wa-dialog[open]");

    // A column that takes NULL is the catalog's alone: nothing is said, and nothing asked.
    await assessed(page, () => addColumn(page, "extra", "text"));
    await bar.getByRole("button", { name: "SQL", exact: true }).click();
    await expect(statements).toContainText("ADD COLUMN");
    await expect(bar.getByText(/block|not known|rewrites/i)).toHaveCount(0);
    await apply.click();
    await expect(toast(page, "Applied 1 structure change")).toBeVisible();
    await toastGone(page, "Applied 1 structure change");

    await assessed(page, () => retype(page, "qty", "bigint"));
    const chip = bar.getByRole("button", { name: alarm });
    await expect(chip).toBeVisible();
    await expect(chip).toHaveAttribute("aria-expanded", "false");
    await chip.click();
    await expect(statements).toContainText("ALTER COLUMN");
    await expect(statements).toContainText("Blocks reads and writes while it rewrites the table");
    await expect(statements).toContainText("about 60,000 rows");
    await expect(statements).toContainText("ACCESS EXCLUSIVE");
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await expectAccessible(page, `what a structure change blocks, ${scheme}`);
    }
    await page.emulateMedia({ colorScheme: null });

    await apply.click();
    await expect(warned.getByRole("list", { name: "What blocks the table" })).toContainText(
      "change column qty's type: rewrites the table",
    );
    await expect(openDialog(page, "Apply and block reads and writes")).toContainText(
      `${schema}.orders, about 60,000 rows`,
    );
    await expectAccessible(
      page,
      "the question before a change that blocks a table",
      "wa-dialog[open]",
    );
    await warned.getByRole("button", { name: "Cancel" }).click();
    await expect(warned).toHaveCount(0);
    await expect(bar.getByText("1 pending change", { exact: true })).toBeVisible();
    await apply.click();
    await warned.getByRole("button", { name: "Apply" }).click();
    await expect(toast(page, "Applied 1 structure change")).toBeVisible();
    await toastGone(page, "Applied 1 structure change");

    // The same rewrite of twelve rows is said among the statements alone, and Apply does not ask.
    await openTable(page, schema, "regions");
    await page.getByRole("tab", { name: "Structure" }).click();
    await assessed(page, () => retype(page, "qty", "bigint"));
    await expect(bar.getByRole("button", { name: /blocks/ })).toHaveCount(0);
    await bar.getByRole("button", { name: "SQL", exact: true }).click();
    await expect(statements).toContainText("Rewrites the table, blocking reads and writes");
    await apply.click();
    await expect(toast(page, "Applied 1 structure change")).toBeVisible();
  });
});

test("a compare marks the changes that block a table, offers the gentler way as SQL, and asks before it applies them", async ({
  page,
}) => {
  await withSchemas(
    `${tables} CREATE INDEX orders_note ON SRC.orders (note);`,
    async (source, target) => {
      await connect(page);
      await connectionMenu(page, "Compare schemas…");
      await page.waitForURL(/\/compare\?/);
      await pick(page, "Target schema", target);
      await assessed(page, () => pick(page, "Source schema", source));
      const list = page.getByRole("list", { name: "Differences", exact: true });
      const checked = checkedChanges(page);
      // A new type may lose data, so it starts unchecked.
      await assessed(page, () => flip(page, "Change column qty of table orders", "checkbox"));
      await expect(list.getByText("blocks reads and writes", { exact: true })).toHaveCount(2);
      const chip = checked.getByRole("button", { name: "2 block a table" });
      await chip.click();
      const said = checked.getByRole("list", { name: "What the checked changes block" });
      await expect(said).toContainText(`in ${target}`);
      await expect(said).toContainText("Blocks reads and writes while it rewrites the table");
      await expect(checked.getByLabel("Statements of the checked changes")).toContainText(
        "ADD COLUMN",
      );
      for (const scheme of ["light", "dark"] as const) {
        await page.emulateMedia({ colorScheme: scheme });
        await expectAccessible(page, `what a compare's changes block, ${scheme}`);
      }
      await page.emulateMedia({ colorScheme: null });

      await checked.getByRole("button", { name: /^Apply/ }).click();
      const asking = openDialog(page, `Apply to ${target}`);
      await expect(asking).toContainText("2 of these changes block a table");
      await expect(asking).toContainText("orders: change column qty's type");
      await asking.getByRole("button", { name: "Cancel" }).click();

      await said
        .getByRole("button", { name: /^Open as SQL the gentler way/ })
        .first()
        .click();
      await page.waitForURL(/\/q\//);
      await expect(page.getByRole("textbox", { name: "SQL editor" })).toContainText(
        "CREATE INDEX CONCURRENTLY",
      );
    },
  );
});
