import { existsSync, readFileSync, statSync, writeFileSync } from "node:fs";

import { expect, type Page, test } from "@playwright/test";

import {
  checkedChanges,
  connect,
  connectionMenu,
  expectAccessible,
  openDialog,
  pick,
  postgres,
  searchPalette,
  toast,
  withSchemas,
} from "./helpers";

const schemas = `
  CREATE FUNCTION SRC.touch() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$;
  CREATE TABLE SRC.users (id integer PRIMARY KEY, email text NOT NULL DEFAULT 'none');
  CREATE INDEX users_email ON SRC.users (email);
  CREATE TRIGGER users_touch BEFORE UPDATE ON SRC.users FOR EACH ROW EXECUTE FUNCTION SRC.touch();
  CREATE TABLE SRC.orders (id integer PRIMARY KEY, user_id integer REFERENCES SRC.users (id), total numeric(10,2) CHECK (total >= 0));
  CREATE VIEW SRC.named AS SELECT id FROM SRC.users;
  CREATE FUNCTION TGT.touch() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$;
  CREATE TABLE TGT.users (id integer PRIMARY KEY, email text);
  CREATE TABLE TGT.legacy (id integer PRIMARY KEY);`;

/** compareWith opens a compare with the file at path as its source, and a schema as its target. */
async function compareWith(page: Page, path: string, target: string) {
  await searchPalette(page, "Compare with a schema snapshot");
  await page.keyboard.press("Enter");
  const asking = openDialog(page, "Compare with a schema snapshot");
  await asking.getByRole("textbox", { name: "schema snapshot's path" }).fill(path);
  await asking.getByRole("button", { name: "Compare", exact: true }).click();
  await expect(page.getByRole("link", { name: /^Compare shop\.schema\.json → / })).toBeVisible();
  await pick(page, "Target schema", target);
}

test("a schema is saved to a file, which is left alone while nothing changes and never replaced by a path typed", async ({
  page,
}, testInfo) => {
  const path = testInfo.outputPath("shop.schema.json");
  await withSchemas(schemas, async (source) => {
    await connect(page);
    const save = async () => {
      await connectionMenu(page, "Save schema snapshot…");
      const dialog = openDialog(page, "Save a schema snapshot");
      await pick(page, "Schema", source);
      await expect(dialog.getByText("2 tables", { exact: true })).toBeVisible();
      await dialog.getByRole("textbox", { name: "File" }).fill(path);
      return dialog;
    };
    const dialog = await save();
    await expect(dialog.getByText("1 trigger", { exact: true })).toBeVisible();
    await expect(dialog.getByText("Rows; grants and owners;")).toBeVisible();
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await expectAccessible(page, `the Save a snapshot dialog, ${scheme}`);
    }
    await page.emulateMedia({ colorScheme: null });
    await dialog.getByRole("button", { name: "Save snapshot" }).click();
    await expect(toast(page, `Saved a snapshot of ${source} to shop.schema.json`)).toBeVisible();
    const text = readFileSync(path, "utf8");
    expect(text).toMatch(/^\{\n {2}"dbselect_schema_snapshot": 1,\n {2}"engine": "postgresql",\n/);
    expect(text).not.toMatch(/localhost|"username"|"host"/);

    const written = statSync(path).mtimeMs;
    await (await save()).getByRole("button", { name: "Save snapshot" }).click();
    await expect(toast(page, "shop.schema.json already holds this structure")).toBeVisible();
    expect(statSync(path).mtimeMs).toBe(written);

    await postgres(`ALTER TABLE ${source}.users ADD COLUMN added date`);
    const again = await save();
    await again.getByRole("button", { name: "Save snapshot" }).click();
    await expect(again.getByText("The snapshot was not saved")).toBeVisible();
    expect(readFileSync(path, "utf8")).toBe(text);
  });
});

test("a snapshot is a compare's source: its drops are listed unchecked, its SQL is shown whole before it runs, and the target can be saved first", async ({
  page,
}, testInfo) => {
  const path = testInfo.outputPath("shop.schema.json");
  const before = testInfo.outputPath("before.schema.json");
  await withSchemas(schemas, async (source, target) => {
    await connect(page);
    const id = new URL(page.url()).pathname.split("/")[2];
    await page.goto(`/c/${id}/compare?from=${source}&to=${target}`);
    const more = page.getByRole("button", { name: /^More/ });
    await more.click();
    await page.getByRole("menuitem", { name: "Save snapshot of source…" }).click();
    const saving = openDialog(page, `Save a snapshot of ${source}`);
    await saving.getByRole("textbox", { name: "File" }).fill(path);
    await saving.getByRole("button", { name: "Save snapshot" }).click();
    await expect(toast(page, "Saved a snapshot")).toBeVisible();

    await compareWith(page, path, target);
    await expect(page.locator(".pane-facts").getByText(/^PostgreSQL \d/)).toBeVisible();
    await expect(page.getByText(/^taken /)).toBeVisible();
    await expect(page.getByRole("radio", { name: "Data" })).toBeDisabled();
    await expect(page.getByRole("button", { name: "Swap" })).toBeDisabled();
    const list = page.getByRole("list", { name: "Differences", exact: true });
    await expect(list.getByRole("checkbox", { name: "Add table orders" })).toBeChecked();
    await expect(list.getByRole("checkbox", { name: "Add view named" })).toBeChecked();
    await expect(list.getByRole("checkbox", { name: "Drop table legacy" })).not.toBeChecked();
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await expectAccessible(page, `a compare with a schema snapshot, ${scheme}`);
    }
    await page.emulateMedia({ colorScheme: null });

    const bar = checkedChanges(page);
    await bar.getByText(`Save a snapshot of ${target} first`).click();
    await bar.getByRole("button", { name: /^Apply/ }).click();
    const first = openDialog(page, `Save a snapshot of ${target}`);
    await first.getByRole("button", { name: "Cancel" }).click();
    await expect(first).toBeHidden();
    await expect(openDialog(page, `Apply to ${target}`)).toBeHidden();
    await bar.getByRole("button", { name: /^Apply/ }).click();
    await first.getByRole("textbox", { name: "File" }).fill(before);
    await first.getByRole("button", { name: "Save snapshot" }).click();
    const asking = openDialog(page, `Apply to ${target}`);
    await expect(asking).toContainText(
      "A view, a trigger, a function, or a default in a file can carry any SQL",
    );
    expect(existsSync(before)).toBe(true);
    const script = asking.getByLabel("Every statement that will run");
    await expect(script).toContainText(`CREATE TABLE "${target}"."orders"`);
    await expect(script).toContainText(`CREATE VIEW "${target}"."named"`);
    await expectAccessible(page, "the script a snapshot's changes run");
    await asking.getByRole("button", { name: /^Apply \d+ changes$/ }).click();
    await expect(toast(page, `changes to ${target}`)).toBeVisible();
    await expect(list.getByRole("checkbox")).toHaveCount(1);
    await postgres(`DROP TABLE ${target}.legacy`);
    await page.getByRole("button", { name: "Compare again" }).click();
    await expect(
      page.getByRole("heading", { name: `${target} matches the snapshot` }),
    ).toBeVisible();
  });
});

test("a file that is no snapshot, one of a newer format, and one of another engine are each named", async ({
  page,
}, testInfo) => {
  const path = testInfo.outputPath("shop.schema.json");
  const file = (format: number, engine: string, rest = "") =>
    `{\n  "dbselect_schema_snapshot": ${format},\n  "engine": "${engine}",\n  "server_version": "14.9",\n  "schema": "shop",\n${rest}  "taken": "2026-01-31T12:00:00Z"\n}\n`;
  writeFileSync(path, file(1, "postgresql", `  "tabels": [],\n`));
  await withSchemas("CREATE TABLE TGT.users (id integer)", async (_, target) => {
    await connect(page);
    await compareWith(page, path, target);
    await expect(page.getByText("The file could not be read as a schema snapshot")).toBeVisible();
    await expect(page.getByText(/^Line 6: .*unknown key tabels/)).toBeVisible();
    const again = page.getByRole("button", { name: "Read it again" });

    writeFileSync(path, file(9, "postgresql"));
    await again.click();
    await expect(page.getByText("This snapshot is newer than this dbSelect")).toBeVisible();
    await expect(page.getByText(/^It is format 9, and this version reads up to/)).toBeVisible();

    writeFileSync(path, file(1, "mysql"));
    await again.click();
    await expect(
      page.getByText("This snapshot is of MySQL, and the target is PostgreSQL"),
    ).toBeVisible();
    await expectAccessible(page, "a snapshot of another engine");

    const secret = `  "unread": [{ "kind": "table", "name": "users" }],\n`;
    writeFileSync(path, file(1, "postgresql", secret));
    await again.click();
    await expect(
      page.getByRole("heading", { name: `${target} matches the snapshot` }),
    ).toBeVisible();
    await expect(page.getByText(/^The snapshot is from PostgreSQL 14\.9 and /)).toBeVisible();
    await expect(page.getByText("1 thing was not read when this snapshot was")).toBeVisible();
    await page.getByRole("button", { name: "Show them" }).click();
    await expect(
      page.getByRole("list", { name: "In the target alone" }).getByRole("listitem"),
    ).toHaveText(["table users"]);
    await expectAccessible(page, "a snapshot of another major version");
  });
});
