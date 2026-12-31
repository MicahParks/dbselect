import { writeFileSync } from "node:fs";

import { expect, type Page, test } from "@playwright/test";

import {
  checkedChanges,
  connect,
  downloaded,
  expectAccessible,
  openDialog,
  pick,
  searchPalette,
  toast,
  withSchemas,
} from "./helpers";

const broken = `Table users {
  id integer [pk]
  email
}
`;

const file = `// drawn by hand
Table users {
  id int [pk]
  email text [not null]
}

Table orders [note: 'what was bought'] {
  id integer [pk, increment]
  user_id int [not null, ref: > users.id]
  state order_state [not null, default: 'new']
  total numeric(10,2) [not null, default: 0]
  tax money2
  placed_at timestamptz [default: \`now()\`]

  indexes {
    (user_id, placed_at) [name: 'orders_user_placed']
  }
  checks {
    \`total >= 0\` [name: 'orders_total_check']
  }
}

Enum order_state {
  new
  paid
}
`;

/** compareWith opens a compare with the file at path as its source, from the palette. */
async function compareWith(page: Page, path: string) {
  await searchPalette(page, "Compare with a DBML file");
  await page.keyboard.press("Enter");
  const asking = openDialog(page, "Compare with a DBML file");
  await asking.getByRole("textbox", { name: "DBML file's path" }).fill(path);
  await asking.getByRole("button", { name: "Compare", exact: true }).click();
  await expect(page.getByRole("link", { name: /^Compare shop\.dbml → / })).toBeVisible();
}

test("a DBML file is a compare's source: what is wrong is named by its line, a type nobody knows is left out, the script is shown, and nothing is dropped", async ({
  page,
  context,
}, testInfo) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  const path = testInfo.outputPath("shop.dbml");
  writeFileSync(path, broken);
  const statements = `
    CREATE TABLE TGT.users (id integer PRIMARY KEY, email text, legacy text);
    CREATE TABLE TGT.audit (id integer PRIMARY KEY);
    CREATE VIEW TGT.named AS SELECT id FROM TGT.users;`;
  await withSchemas(statements, async (_, target) => {
    await connect(page);
    await compareWith(page, path);
    await pick(page, "Target schema", target);

    await expect(page.getByText("The file could not be read as DBML")).toBeVisible();
    await expect(page.getByText(/^Line 4, column 1: column email needs a type/)).toBeVisible();
    await expect(page.getByRole("button", { name: "Swap" })).toBeDisabled();
    await expect(page.getByRole("radio", { name: "Data" })).toBeDisabled();

    // The file is read from its place again, so one mended needs no new pick.
    writeFileSync(path, file);
    await page.getByRole("button", { name: "Read it again" }).click();
    const list = page.getByRole("list", { name: "Differences", exact: true });
    await expect(list.getByRole("checkbox", { name: /^Add table orders$/ })).toBeChecked();
    await expect(list.getByText("without tax")).toBeVisible();
    await expect(list.getByRole("checkbox", { name: /^Add enum type order_state$/ })).toBeChecked();
    await expect(page.getByText("1 column has a type PostgreSQL does not know")).toBeVisible();
    await expect(page.getByText("money2", { exact: true })).toBeVisible();
    await expect(list.getByRole("checkbox", { name: /^Drop / })).toHaveCount(0);
    await expect(page.getByText(/^1 table and 1 column are in /)).toBeVisible();
    await page.getByRole("button", { name: "Show them" }).click();
    const alone = page.getByRole("list", { name: "In the target alone" });
    await expect(alone.getByRole("listitem")).toHaveText(["users.legacy", "audit"]);
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await expectAccessible(page, `a compare with a DBML file, ${scheme}`);
    }
    await page.emulateMedia({ colorScheme: null });

    // Nothing here drops, and the script is still read before it runs.
    await checkedChanges(page)
      .getByRole("button", { name: /^Apply/ })
      .click();
    const asking = openDialog(page, `Apply to ${target}`);
    await expect(asking).toContainText("1 column is left out");
    const script = asking.getByLabel("Every statement that will run");
    await expect(script).toContainText(
      `CREATE TYPE "${target}"."order_state" AS ENUM ('new', 'paid')`,
    );
    await expect(script).toContainText(`CREATE TABLE "${target}"."orders"`);
    await expectAccessible(page, "the script a file's changes run");
    await asking.getByRole("button", { name: /^Apply \d+ changes$/ }).click();
    await expect(toast(page, `changes to ${target}`)).toBeVisible();
    await expect(
      page.getByRole("heading", { name: `${target} has everything the file says` }),
    ).toBeVisible();

    // The schema goes out as DBML from its diagram, and what DBML cannot say is said.
    await page.goto(`/c/${new URL(page.url()).pathname.split("/")[2]}/er/${target}`);
    await page.getByRole("button", { name: "Export", exact: true }).click();
    await page.getByRole("menuitem", { name: "Copy as DBML" }).click();
    await expect(toast(page, "Copied the diagram as DBML")).toBeVisible();
    const copied = await page.evaluate(() => navigator.clipboard.readText());
    expect(copied).toContain("user_id integer [not null]");
    expect(copied).toContain("Ref orders_user_id_fkey: orders.user_id > users.id");

    await page.getByRole("button", { name: "Export", exact: true }).click();
    await page.getByRole("menuitem", { name: "Export schema as DBML…" }).click();
    const exporting = openDialog(page, `Export ${target} as DBML`);
    await expect(exporting.getByText("3 tables")).toBeVisible();
    await exporting.getByRole("button", { name: /^1 view/ }).click();
    await expect(exporting.getByText("named", { exact: true })).toBeVisible();
    await expectAccessible(page, "the Export as DBML dialog");
    const download = page.waitForEvent("download");
    await exporting.getByRole("button", { name: "Save as file…" }).click();
    const saved = await downloaded(download);
    expect(saved.bytes.toString()).toContain("//   1 view: named");
    expect(saved.bytes.toString()).toContain(copied);

    // What was written is the schema: read back, it has no difference.
    writeFileSync(path, saved.bytes);
    await page.getByRole("link", { name: /^Compare shop\.dbml → / }).click();
    await page.waitForURL(/\/compare\?/);
    await page.reload();
    await expect(
      page.getByRole("heading", { name: `${target} has everything the file says` }),
    ).toBeVisible();
  });
});
