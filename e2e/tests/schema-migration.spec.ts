import { existsSync, readFileSync, statSync } from "node:fs";

import { expect, type Page, test } from "@playwright/test";

import {
  checkedChanges,
  connect,
  expectAccessible,
  openDialog,
  pick,
  postgres,
  searchPalette,
  toast,
  withSchemas,
} from "./helpers";

const schemas = `
  CREATE TABLE SRC.users (id integer PRIMARY KEY, email text NOT NULL DEFAULT 'none', added date);
  CREATE INDEX users_added ON SRC.users (added DESC);
  CREATE VIEW SRC.named AS SELECT id FROM SRC.users;
  CREATE TABLE TGT.users (id integer PRIMARY KEY, email text NOT NULL DEFAULT 'none', phone text);
  CREATE INDEX users_email ON TGT.users (email COLLATE "C");
  CREATE TABLE TGT.legacy (id integer PRIMARY KEY);`;

/** choose answers the dialog that asks for a snapshot, on a side. */
async function choose(page: Page, side: "source" | "target", path: string) {
  const asking = openDialog(
    page,
    side === "target" ? "A schema snapshot as the target" : "Compare with a schema snapshot",
  );
  await asking.getByRole("textbox", { name: "schema snapshot's path" }).fill(path);
  await asking.getByRole("button", { name: "Compare", exact: true }).click();
  await expect(asking).toBeHidden();
}

/** save saves a snapshot of one side of the compare on screen. */
async function save(page: Page, side: "source" | "target", schema: string, path: string) {
  await page.getByRole("button", { name: /^More/ }).click();
  await page.getByRole("menuitem", { name: `Save snapshot of ${side}…` }).click();
  const saving = openDialog(page, `Save a snapshot of ${schema}`);
  await saving.getByRole("textbox", { name: "File" }).fill(path);
  await saving.getByRole("button", { name: "Save snapshot" }).click();
  await expect(toast(page, `Saved a snapshot of ${schema}`)).toBeVisible();
}

test("two snapshots with no connection of theirs open become an up and a down, each naming what it cannot do", async ({
  page,
}, testInfo) => {
  const [now, before] = [testInfo.outputPath("now.schema.json"), testInfo.outputPath("old.json")];
  const [up, down] = [testInfo.outputPath("7.up.sql"), testInfo.outputPath("7.down.sql")];
  await withSchemas(schemas, async (source, target) => {
    await connect(page);
    const id = new URL(page.url()).pathname.split("/")[2];
    await page.goto(`/c/${id}/compare?from=${source}&to=${target}`);
    await save(page, "source", source, now);
    await save(page, "target", target, before);

    await page.goto("/connect");
    await expect(page.getByRole("heading", { name: "Connect to a database" })).toBeVisible();
    await searchPalette(page, "Compare two schema snapshots");
    await page.keyboard.press("Enter");
    await expect(page.getByRole("heading", { name: "Pick the target snapshot" })).toBeVisible();
    await expectAccessible(page, "a compare of files with nothing picked");
    await page.getByRole("button", { name: "Choose the target…" }).click();
    await choose(page, "target", before);
    await page.getByRole("button", { name: "Choose the source…" }).click();
    await choose(page, "source", now);

    const list = page.getByRole("list", { name: "Differences", exact: true });
    await expect(list.getByRole("checkbox", { name: "Add view named" })).toBeChecked();
    await expect(list.getByRole("checkbox", { name: "Drop table legacy" })).not.toBeChecked();
    await expect(page.getByRole("button", { name: /^Apply/ })).toHaveCount(0);
    await page.getByRole("button", { name: /^More/ }).click();
    await page.getByRole("menuitem", { name: "Check drops too" }).click();
    const bar = checkedChanges(page);
    await bar.getByRole("button", { name: "SQL" }).click();
    const sql = bar.getByLabel("Statements of the checked changes");
    await expect(sql).toContainText(`DROP TABLE "${target}"."legacy"`);
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await expectAccessible(page, `a compare of two snapshots, ${scheme}`);
    }

    await bar.getByRole("button", { name: "Write migration…" }).click();
    const dialog = openDialog(page, "Write migration");
    const lost = dialog.getByRole("list", { name: "What the down file does not do" });
    await expect(lost).toContainText("legacy");
    await expect(lost).toContainText("phone");
    await dialog.getByRole("textbox", { name: "Up file" }).fill(up);
    await expect(dialog.getByRole("textbox", { name: "Down file" })).toHaveJSProperty(
      "value",
      down,
    );
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await expectAccessible(page, `the Write migration dialog, ${scheme}`);
    }
    await page.emulateMedia({ colorScheme: null });
    await dialog.getByRole("button", { name: "Write both files" }).click();
    await expect(toast(page, "Wrote 7.up.sql and 7.down.sql. Nothing was run.")).toBeVisible();
    const [made, taken] = [readFileSync(up, "utf8"), readFileSync(down, "utf8")];
    expect(made).toMatch(/^BEGIN;$/m);
    expect(made).toContain(`DROP TABLE "${target}"."legacy";`);
    expect(taken).toContain(`CREATE TABLE "${target}"."legacy"`);
    expect(taken).toContain("The rows of the table legacy are not brought back");
    expect(made + taken).not.toMatch(/localhost|password/);

    await postgres(made);
    await postgres(taken);
    await bar.getByRole("button", { name: "Write migration…" }).click();
    const again = openDialog(page, "Write migration");
    await again.getByRole("textbox", { name: "Up file" }).fill(testInfo.outputPath("8.sql"));
    await again.getByRole("textbox", { name: "Down file" }).fill(down);
    const written = statSync(down).mtimeMs;
    await again.getByRole("button", { name: "Write both files" }).click();
    await expect(again.getByText("The migration was not written")).toBeVisible();
    expect(statSync(down).mtimeMs).toBe(written);
    expect(existsSync(testInfo.outputPath("8.sql"))).toBe(false);
  });
});

test("a compare of two open schemas writes a migration too, and moves out of its workspace for a file as the target", async ({
  page,
}, testInfo) => {
  const before = testInfo.outputPath("old.schema.json");
  await withSchemas(schemas, async (source, target) => {
    await connect(page);
    const id = new URL(page.url()).pathname.split("/")[2];
    await page.goto(`/c/${id}/compare?from=${source}&to=${target}`);
    await save(page, "target", target, before);
    await checkedChanges(page).getByRole("button", { name: "Write migration…" }).click();
    const dialog = openDialog(page, "Write migration");
    const up = testInfo.outputPath("live.sql");
    await dialog.getByRole("textbox", { name: "Up file" }).fill(up);
    await dialog.getByRole("button", { name: "Write both files" }).click();
    await expect(toast(page, "Wrote live.sql and live.down.sql")).toBeVisible();
    expect(readFileSync(up, "utf8")).toContain(`ALTER TABLE "${target}"."users"`);

    await pick(page, "Target connection", "A schema snapshot…");
    await choose(page, "target", before);
    await expect(page).toHaveURL(/\/compare\?target=/);
    const list = page.getByRole("list", { name: "Differences", exact: true });
    await expect(list.getByRole("checkbox", { name: "Add view named" })).toBeChecked();
    await expect(checkedChanges(page)).toContainText("Nothing is applied to a file.");

    await page.getByRole("button", { name: "Swap" }).click();
    await expect(page).toHaveURL(new RegExp(`/c/${id}/compare\\?.*to=${source}`));
    await expect(list.getByRole("checkbox", { name: "Drop view named" })).not.toBeChecked();
    await page.getByRole("button", { name: "Swap" }).click();
    await expect(page).toHaveURL(/\/compare\?target=/);
    await expect(list.getByRole("checkbox", { name: "Add view named" })).toBeChecked();
  });
});
