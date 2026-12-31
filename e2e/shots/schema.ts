// The schema shots: for the landing page, staged structure changes with the SQL that applies them, a schema's ER
// diagram whole and centred on one table, and a sequence's settings with a change waiting; for the docs, the New
// table dialog with its statement, the Drop table dialog with the name typed, and the landing's structure changes
// and ER diagram in the docs' width. Nothing here is applied, created, or dropped.
import { expect, type Locator } from "@playwright/test";
import { connectionMenu, structureMenu } from "../tests/screens.ts";

import { dialogBox, type Shot, type Stage, unfocus } from "./stage.ts";

// The ER diagram of the connection's default schema, app, from the connection's menu.
async function diagramOf(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod", "app");
  await connectionMenu(page, "ER diagram");
  await page.waitForURL(/\/er\/app$/);
  const diagram = page.getByRole("group", { name: "ER diagram of app" });
  await diagram.getByRole("link", { name: "Open accounts" }).waitFor();
  return diagram;
}

// app.monitors' Structure tab with the sidebar hidden and three changes staged, a column added, a default changed,
// and the table's comment, and the bar's SQL open on their statements. None of the three reads or rewrites the rows:
// a change that does is followed by what it locks, which would leave the columns no room.
async function structure(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod", "app");
  await stage.table("app", "monitors");
  await page.getByRole("tab", { name: "Structure" }).click();
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  const drawer = page.locator("wa-drawer[open]");

  await page.getByRole("button", { name: "Add column", exact: true }).first().click();
  await drawer.getByRole("textbox", { name: "Name" }).fill("timeout_ms");
  await drawer.getByRole("textbox", { name: "Type" }).fill("integer");
  await drawer.getByRole("switch", { name: "Takes NULL" }).press("Space");
  await drawer.getByRole("textbox", { name: "Default" }).fill("5000");
  await drawer.getByRole("button", { name: "Add column" }).click();
  await drawer.waitFor({ state: "hidden" });

  // The drawer takes the focus to its first field a moment after it opens, and a fill begun before that types
  // into Name, which staged a rename in place of the default. Default is filled until both fields read right.
  await page.getByRole("button", { name: "Edit column interval_seconds" }).click();
  const name = drawer.getByRole("textbox", { name: "Name" });
  const fallback = drawer.getByRole("textbox", { name: "Default" });
  for (let attempt = 0; ; attempt++) {
    await fallback.fill("30");
    if ((await name.inputValue()) === "interval_seconds" && (await fallback.inputValue()) === "30")
      break;
    if (attempt === 5) throw new Error("interval_seconds' default would not take 30");
    await name.fill("interval_seconds");
  }
  await drawer.getByRole("button", { name: "Save column" }).click();
  await drawer.waitFor({ state: "hidden" });

  await page.getByRole("button", { name: "Edit comment" }).click();
  const dialog = page.locator("wa-dialog[open]");
  await dialog
    .getByRole("textbox", { name: "Comment" })
    .fill("An endpoint, port, host, or cron job an account watches.");
  await dialog.getByRole("button", { name: "Save comment" }).click();
  await dialog.waitFor({ state: "hidden" });

  const bar = page.getByRole("region", { name: "Pending structure changes" });
  await bar.getByText("3 pending changes", { exact: true }).waitFor();
  await bar.getByRole("button", { name: "SQL" }).click();
  const statements = bar.getByLabel("Statements of the pending structure changes");
  await statements.getByText("SET DEFAULT 30").waitFor();

  // Staging the comment left the page at Overview: the bar's own jump takes it back to the columns. The jump stops
  // a fraction of a pixel short of where the bar counts Columns as the section in sight, so the wheel takes it
  // the rest of the way, which also shows the listing's lower frame clear of the bar.
  const sections = page.getByRole("group", { name: "Sections" });
  await sections.getByRole("button", { name: /^Columns/ }).click();
  await page
    .getByRole("grid", { name: "Columns" })
    .getByText("timeout_ms", { exact: true })
    .waitFor();
  await page.mouse.move(640, 400);
  await page.mouse.wheel(0, 16);
  await sections.locator("[aria-current='true']").getByText("Columns").waitFor();
}

// The diagram of app with the pointer on monitors, whose keys the diagram then draws in the brand's blue: the
// picture is about the keys, and this is how the diagram shows a table's.
async function diagramKeys(stage: Stage) {
  const diagram = await diagramOf(stage);
  await diagram.getByRole("link", { name: "Open alerts" }).waitFor();
  await stage.settled();
  await diagram.getByRole("link", { name: "Open monitors" }).hover();
}

// A column added to New table's form, numbered n. Add column gives the new column's name the focus a moment after
// it is pressed, which is waited for: a field filled before then loses its text to the name.
async function addColumn(form: Locator, n: number, name: string, type: string) {
  await form.getByRole("button", { name: "Add column" }).click();
  await form
    .locator("li.new-column")
    .nth(n - 1)
    .locator("wa-input:focus-within")
    .first()
    .waitFor();
  await form.getByRole("textbox", { name: `Name of column ${n}` }).fill(name);
  await form.getByRole("textbox", { name: `Type of column ${n}` }).fill(type);
}

export const shots: Shot[] = [
  {
    // The sidebar is hidden: beside it the listing is too narrow for interval_seconds and for kind's default, and
    // breaks each inside a word. At this height the ten columns end clear of the bar and the next section is out of
    // sight.
    name: "schema-structure",
    viewport: { width: 1280, height: 848 },
    scene: structure,
  },
  {
    // At this height the nine tables fit their pane at 92%.
    name: "schema-diagram",
    viewport: { width: 1280, height: 880 },
    keepPointer: true,
    scene: diagramKeys,
  },
  {
    // accounts and the four tables one key from it, at full size, with the pointer on accounts.
    name: "schema-diagram-accounts",
    viewport: { width: 1280, height: 720 },
    keepPointer: true,
    scene: async (stage) => {
      const { page } = stage;
      const diagram = await diagramOf(stage);
      await page.getByRole("combobox", { name: "Centre on" }).click();
      await page.getByRole("option", { name: "accounts", exact: true }).click();
      await page.getByText("5 of 9 tables").waitFor();
      // The select keeps the focus, and its ring, after a pick.
      await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
      await stage.settled();
      await diagram.getByRole("link", { name: "Open accounts" }).hover();
    },
  },
  {
    // The sequence invoice numbers come from, with a larger cache staged and the ALTER SEQUENCE it will run.
    name: "schema-sequence",
    viewport: { width: 1280, height: 720 },
    scene: async (stage) => {
      const { page } = stage;
      await stage.workspace("acme-prod");
      const schema = await stage.expand("billing");
      await schema.getByText("Sequences", { exact: true }).click();
      await schema.getByText("invoice_number_seq", { exact: true }).click();
      await page.waitForURL(/\/s\/billing\/invoice_number_seq$/);
      await page.getByRole("heading", { name: "Settings" }).waitFor();
      await page.getByRole("button", { name: "Edit sequence" }).click();
      const drawer = page.locator("wa-drawer[open]");
      // The drawer focuses Increment once it is shown, and a fill begun before then would type into it.
      await expect(drawer.getByRole("textbox", { name: "Increment" })).toBeFocused();
      await drawer.getByRole("textbox", { name: "Cache" }).fill("20");
      await drawer.getByRole("button", { name: "Save sequence" }).click();
      await drawer.waitFor({ state: "hidden" });
      const bar = page.getByRole("region", { name: "Pending sequence changes" });
      await bar.getByRole("button", { name: "SQL" }).click();
      await bar.getByLabel("Statements of the pending sequence changes").waitFor();
    },
  },
  {
    // The landing's structure changes at the docs' width, where the listing breaks interval_seconds and kind's
    // default inside a word even with the sidebar away. At this height its lower frame ends clear of the bar and the
    // keys' section is out of sight.
    name: "structure-changes",
    viewport: { width: 1024, height: 888 },
    scene: structure,
  },
  {
    // The landing's diagram at the docs' width, beside the sidebar: at this height the nine tables fit their pane at
    // 76%, their names and columns still read.
    name: "er-diagram",
    viewport: { width: 1024, height: 880 },
    keepPointer: true,
    scene: diagramKeys,
  },
  {
    // The dialog whole: a table for monitors' maintenance windows in app, its id key as the dialog starts it, a
    // monitor that cannot be NULL, and a start that defaults to now(), with the statement written from them.
    name: "schema-new-table",
    viewport: { width: 1024, height: 900 },
    scene: async (stage) => {
      const { page } = stage;
      await stage.workspace("acme-prod", "app");
      await page.getByRole("button", { name: "New table" }).click();
      const form = page.locator("wa-dialog[open]");
      await form.getByRole("combobox", { name: "Schema" }).click();
      await page.getByRole("option", { name: "app", exact: true }).click();
      await form.getByRole("textbox", { name: "Table name" }).fill("maintenance_windows");
      await addColumn(form, 2, "monitor_id", "bigint");
      await form
        .locator("li.new-column")
        .nth(1)
        .getByRole("checkbox", { name: "NULL" })
        .press("Space");
      await addColumn(form, 3, "starts_at", "timestamptz");
      await form.getByRole("textbox", { name: "Default of column 3" }).fill("now()");
      await form.getByLabel("Statement").getByText("now()").waitFor();
      await unfocus(page);
    },
    clip: dialogBox,
  },
  {
    // The dialog whole, over app.events: its rows, its size, and its indexes counted, and the name typed, so Drop
    // table is the one button left to press.
    name: "schema-drop-table",
    viewport: { width: 1024, height: 720 },
    scene: async (stage) => {
      const { page } = stage;
      await stage.workspace("acme-prod", "app");
      await stage.table("app", "events");
      await page.getByRole("tab", { name: "Structure" }).click();
      await structureMenu(page);
      await page.getByRole("menuitem", { name: /^Drop table/ }).click();
      const form = page.locator("wa-dialog[open]");
      await form.getByRole("list", { name: "What goes with the table" }).waitFor();
      await form.getByRole("textbox", { name: "Type events to drop it" }).fill("events");
      await form
        .getByRole("button", { name: "Drop table" })
        .and(page.locator(":enabled"))
        .waitFor();
      await unfocus(page);
    },
    clip: dialogBox,
  },
];
