import { randomBytes } from "node:crypto";
import { rmSync } from "node:fs";
import { DatabaseSync } from "node:sqlite";

import { expect, type Page, test } from "@playwright/test";

import {
  checkedChanges,
  chooseEngine,
  connect,
  connectionMenu,
  connectOnce,
  expectAccessible,
  flip,
  openDialog,
  postgres,
  toast,
} from "./helpers";

/**
 * withSchemas makes two schemas of a test's own in the compose PostgreSQL, SRC and TGT in the statements given,
 * runs the test's body on their names, and drops them however it ends: the server is every session's.
 */
async function withSchemas(
  statements: string,
  body: (source: string, target: string) => Promise<void>,
) {
  const tag = randomBytes(4).toString("hex");
  const source = `cmp_src_${tag}`;
  const target = `cmp_tgt_${tag}`;
  await postgres(
    `CREATE SCHEMA ${source}; CREATE SCHEMA ${target}; ` +
      statements.replaceAll("SRC", source).replaceAll("TGT", target),
  );
  try {
    await body(source, target);
  } finally {
    await postgres(
      `DROP SCHEMA IF EXISTS ${source} CASCADE; DROP SCHEMA IF EXISTS ${target} CASCADE`,
    );
  }
}

/** pick picks an option of one of a compare's four fields. */
async function pick(page: Page, field: string, option: string | RegExp) {
  await page.getByRole("combobox", { name: field }).click();
  await page.getByRole("option", { name: option, exact: typeof option === "string" }).click();
}

/** openAsSQL opens the checked changes' statements in a query tab, unrun, and sees statement among them. */
async function openAsSQL(page: Page, statement: string) {
  await checkedChanges(page).getByRole("button", { name: "Open as SQL" }).click();
  await page.waitForURL(/\/q\//);
  await expect(page.getByRole("textbox", { name: "SQL editor" })).toContainText(statement);
}

/** compare opens the connection's compare on two schemas of it, once its differences are listed. */
async function compare(page: Page, source: string, target: string) {
  await connectionMenu(page, "Compare schemas…");
  await page.waitForURL(/\/compare\?/);
  await expect(page.getByRole("heading", { name: "Pick the source schema" })).toBeVisible();
  await pick(page, "Target schema", target);
  await pick(page, "Source schema", source);
  await expect(page.getByRole("link", { name: `${source} → ${target}` })).toBeVisible();
  return page.getByRole("list", { name: "Differences", exact: true });
}

/** box is a difference's box, by what it does to what. */
function box(page: Page, name: RegExp) {
  return page.getByRole("checkbox", { name });
}

/** applyButton is the bar's Apply, whatever it counts. */
function applyButton(page: Page) {
  return checkedChanges(page).getByRole("button", { name: /^Apply/ });
}

test("a compare lists what the target lacks or has otherwise, writes the statements, and applies the ticked until the schemas match", async ({
  page,
}) => {
  const statements = `
    CREATE TABLE SRC.users (id integer PRIMARY KEY, email text NOT NULL, last_seen timestamptz);
    CREATE TABLE SRC.invoices (
      id integer PRIMARY KEY,
      user_id integer NOT NULL REFERENCES SRC.users (id),
      total numeric(10,2) NOT NULL DEFAULT 0
    );
    CREATE VIEW SRC.seen AS SELECT id, email FROM SRC.users WHERE last_seen IS NOT NULL;
    CREATE TABLE TGT.users (id integer PRIMARY KEY, email text NOT NULL, legacy_code char(4));
    CREATE INDEX users_legacy_idx ON TGT.users (legacy_code);
    CREATE TABLE TGT.old_audit (id integer PRIMARY KEY, note text);
    INSERT INTO TGT.old_audit VALUES (1, 'kept');`;
  await withSchemas(statements, (source, target) => matched(page, source, target));
});

async function matched(page: Page, source: string, target: string) {
  await connect(page);
  const list = await compare(page, source, target);

  // What adds is ticked; what drops is marked and waits to be ticked.
  await expect(box(page, /^Add table invoices$/)).toBeChecked();
  await expect(box(page, /^Add column last_seen of table users$/)).toBeChecked();
  await expect(box(page, /^Add view seen$/)).toBeChecked();
  await expect(box(page, /^Drop table old_audit$/)).not.toBeChecked();
  await expect(box(page, /^Drop column legacy_code of table users$/)).not.toBeChecked();
  await expect(list.getByText("drop", { exact: true })).not.toHaveCount(0);
  await expect(checkedChanges(page)).toContainText("3 changes checked");

  // The statements follow the boxes.
  await checkedChanges(page).getByRole("button", { name: "SQL", exact: true }).click();
  const written = page.getByLabel("Statements of the checked changes");
  await expect(written).toContainText(`CREATE TABLE "${target}"."invoices"`);
  await expect(written).toContainText("ADD COLUMN");
  await expect(written).not.toContainText("DROP TABLE");
  await flip(page, /^Drop table old_audit$/, "checkbox");
  await expect(written).toContainText(`DROP TABLE "${target}"."old_audit"`);
  await expect(checkedChanges(page)).toContainText("1 destructive");
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await expectAccessible(page, `a compare's differences and their statements, ${scheme}`);
  }
  await page.emulateMedia({ colorScheme: null });

  // Open as SQL puts the same statements in a query tab, unrun.
  await openAsSQL(page, "DROP TABLE");
  await page.getByRole("link", { name: `${source} → ${target}` }).click();
  await expect(box(page, /^Drop table old_audit$/)).toBeChecked();

  // A table's drop takes its name typed.
  await applyButton(page).click();
  const asking = openDialog(page, `Apply to ${target}`);
  const confirm = asking.getByRole("button", { name: "Apply 4 changes" });
  await expect(asking).toContainText("table old_audit");
  await expect(confirm).toBeDisabled();
  await asking.getByRole("textbox", { name: /^Type old_audit/ }).fill("old_audit");
  await confirm.click();
  await expect(toast(page, `Applied 4 changes to ${target}`)).toBeVisible();

  // It compares again: what was applied is gone from the list, and what was left unticked is still there.
  await expect(box(page, /^Add table invoices$/)).toHaveCount(0);
  await expect(box(page, /^Drop table old_audit$/)).toHaveCount(0);
  await expect(box(page, /legacy_code/)).not.toBeChecked();
  await page
    .getByRole("toolbar", { name: "Differences" })
    .getByRole("button", { name: "More", exact: true })
    .click();
  await page.getByRole("menuitem", { name: /^Check drops too/ }).click();
  await applyButton(page).click();
  await openDialog(page, `Apply to ${target}`)
    .getByRole("button", { name: /^Apply \d+ changes?$/ })
    .click();
  await expect(page.getByRole("heading", { name: "The schemas match" })).toBeVisible();
  await expectAccessible(page, "a compare of schemas that match");
}

test("a change the database refuses is said in its words, changes nothing, and is answered by unticking it", async ({
  page,
}) => {
  const statements = `
    CREATE TABLE SRC.users (id integer PRIMARY KEY, email text NOT NULL, name text);
    CREATE TABLE TGT.users (id integer PRIMARY KEY, email text);
    INSERT INTO TGT.users VALUES (1, NULL);`;
  await withSchemas(statements, (source, target) => refused(page, source, target));
});

async function refused(page: Page, source: string, target: string) {
  await connect(page);
  await compare(page, source, target);
  const email = box(page, /column email of table users$/);
  if (!(await email.isChecked())) {
    await flip(page, /column email of table users$/, "checkbox");
  }
  await expect(box(page, /^Add column name of table users$/)).toBeChecked();
  await applyButton(page).click();
  // A change the compare marks as one that may lose data asks first, with no name to type.
  const asking = openDialog(page, `Apply to ${target}`).getByRole("button", { name: /^Apply/ });
  const refusal = checkedChanges(page).getByRole("alert");
  await expect(asking.or(refusal)).toBeVisible();
  if (await asking.isVisible()) {
    await asking.click();
  }
  await expect(refusal).toContainText(`Nothing was changed in ${target}`);
  await expect(refusal).toContainText(/null values/);
  // PostgreSQL rolls a schema change back whole: the column that was ticked beside it is still to add.
  await expect(box(page, /^Add column name of table users$/)).toBeChecked();
  await flip(page, /column email of table users$/, "checkbox");
  await expect(refusal).toHaveCount(0);
  await applyButton(page).click();
  await expect(toast(page, `Applied 1 change to ${target}`)).toBeVisible();
  await expect(box(page, /^Add column name of table users$/)).toHaveCount(0);
}

test("a read-only session compares and writes the statements, and applies nothing", async ({
  page,
}) => {
  const statements = `
    CREATE TABLE SRC.users (id integer PRIMARY KEY, email text);
    CREATE TABLE TGT.users (id integer PRIMARY KEY);`;
  await withSchemas(statements, async (source, target) => {
    await connect(page, { readOnly: true });
    await compare(page, source, target);
    await expect(box(page, /^Add column email of table users$/)).toBeChecked();
    await expect(checkedChanges(page)).toContainText("This session is read-only");
    await expect(applyButton(page)).toHaveCount(0);
    await openAsSQL(page, "ADD COLUMN");
  });
});

test("SQLite compares two files, each an open connection, and Swap moves the compare to the other's workspace", async ({
  page,
}, testInfo) => {
  const files = ["source", "target"].map((side) => testInfo.outputPath(`${side}.db`));
  const [sourceFile, targetFile] = files as [string, string];
  const make = (file: string, sql: string) => {
    rmSync(file, { force: true });
    const db = new DatabaseSync(file);
    db.exec(sql);
    db.close();
  };
  make(
    sourceFile,
    `CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL, pinned INTEGER NOT NULL DEFAULT 0);
     CREATE INDEX notes_pinned ON notes (pinned);`,
  );
  make(targetFile, "CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL);");
  for (const file of files) {
    await page.goto("/connect/new");
    await chooseEngine(page, "SQLite");
    await page.getByRole("textbox", { name: "Database file" }).fill(file);
    await connectOnce(page);
  }
  // The last opened is the target: its workspace is the one shown.
  const targetWorkspace = new URL(page.url()).pathname.split("/")[2]!;
  await connectionMenu(page, "Compare schemas…");
  await page.waitForURL(/\/compare\?/);
  await pick(page, "Source connection", /source\.db/);
  await pick(page, "Source schema", "main");
  await expect(box(page, /^Add column pinned of table notes$/)).toBeChecked();
  await expect(box(page, /^Add index notes_pinned of table notes$/)).toBeChecked();
  await applyButton(page).click();
  await expect(page.getByRole("heading", { name: "The schemas match" })).toBeVisible();
  const columns = new DatabaseSync(targetFile);
  expect(columns.prepare("SELECT name FROM pragma_table_info('notes')").all()).toEqual([
    { name: "id" },
    { name: "body" },
    { name: "pinned" },
  ]);
  columns.close();

  // Swapped, the other file is the target, and the compare is a tab of its workspace.
  await page.getByRole("button", { name: "Swap", exact: true }).click();
  await page.waitForURL((url) => !url.pathname.includes(targetWorkspace));
  await expect(page.getByRole("combobox", { name: "Source connection" })).toHaveValue(/target/);
  await expect(page.getByRole("heading", { name: "The schemas match" })).toBeVisible();
});
