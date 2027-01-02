import { expect, test, type Page } from "@playwright/test";

import {
  browseCustomers,
  cascadeRoundTrip,
  chooseFile,
  committed,
  connect,
  discardPending,
  dropTable,
  editRoundTrip,
  flip,
  importIntoNewTable,
  importJSONIntoNewTable,
  importRoundTrip,
  insertRoundTrip,
  openDialog,
  openTable,
  pagerRange,
  pendingBar,
  postgres,
  stageEdit,
  structureRoundTrip,
  toast,
} from "./helpers";

test.beforeEach(async ({ page }) => {
  await connect(page);
});

test("browses table rows with paging and a WHERE box", async ({ page }) => {
  await browseCustomers(page, "e2e", "customers");
});

test("does not say that a commit whose answer was lost changed nothing", async ({ page }) => {
  await postgres(
    "DROP TABLE IF EXISTS e2e.unheard",
    "CREATE TABLE e2e.unheard (id serial PRIMARY KEY, label text NOT NULL)",
    "INSERT INTO e2e.unheard (label) VALUES ('first')",
  );
  try {
    await connect(page);
    await openTable(page, "e2e", "unheard");
    const bar = pendingBar(page);
    const commits = /\/dbselect\.v1\.DbSelectService\/CommitChanges\b/;
    const message = "the database did not answer the commit";
    for (const [i, answer] of [
      { status: 500, json: { code: "unknown", message } },
      { status: 504, body: "<h1>504 Gateway Time-out</h1>" },
      undefined,
    ].entries()) {
      // Each is committed, and its answer is lost on the way back.
      await page.route(commits, async (route) => {
        if (route.request().postDataJSON().validateOnly) {
          return route.fallback();
        }
        await route.fetch();
        return answer ? route.fulfill(answer) : route.abort();
      });
      await stageEdit(page, i === 0 ? "first" : `edit ${i - 1}`, `edit ${i}`);
      await bar.getByRole("button", { name: "Commit", exact: true }).click();
      await expect(bar.getByRole("alert")).toContainText(
        "Whether anything was changed is not known",
      );
      await expect(bar).not.toContainText("Nothing was changed");
      expect(await postgres("SELECT label FROM e2e.unheard")).toEqual([{ label: `edit ${i}` }]);
      await page.unroute(commits);
      await discardPending(page, bar);
      await page.getByRole("button", { name: "Refresh rows" }).click();
      await expect(page.getByText(`edit ${i}`, { exact: true })).toBeVisible();
    }
  } finally {
    await postgres("DROP TABLE IF EXISTS e2e.unheard");
  }
});

test("draws the pager's range when its page's rows land, its counts grouped and an estimate marked", async ({
  page,
}) => {
  // The table's 120 rows are counted exactly: each page's count is made an estimate of many on its way back, and
  // the page is held while the test looks.
  let held = Promise.resolve();
  const sent: unknown[] = [];
  await page.route(/\/dbselect\.v1\.DbSelectService\/GetRows\b/, async (route) => {
    sent.push(route.request().postDataJSON().total);
    const response = await route.fetch();
    const rows = await response.json();
    await held;
    await route.fulfill({ response, json: { ...rows, total: { value: "1200000", exact: false } } });
  });
  await openTable(page, "e2e", "customers");
  await expect(page.getByText("customer_001")).toBeVisible();
  await expect(pagerRange(page)).toHaveText("1–25 of ~1,200,000");
  const pages = page.getByRole("navigation", { name: "Pages" });
  await expect(pages.getByRole("button", { name: "48,000", exact: true })).toBeVisible();

  let land = () => {};
  held = new Promise((resolve) => {
    land = resolve;
  });
  await page.getByRole("button", { name: "Next page" }).click();
  await expect(pages.getByRole("button", { name: "2", exact: true })).toHaveAttribute(
    "aria-current",
    "page",
  );
  await expect(page.getByText("Loading rows…")).toBeVisible();
  await expect(page.getByText("customer_001")).toBeVisible();
  await expect(pagerRange(page)).toHaveText("1–25 of ~1,200,000");
  land();
  await expect(page.getByText("customer_026")).toBeVisible();
  await expect(pagerRange(page)).toHaveText("26–50 of ~1,200,000");

  await page.getByRole("combobox", { name: "Rows per page" }).click();
  await page.getByRole("option", { name: "100", exact: true }).click();
  await expect(pagerRange(page)).toHaveText("1–100 of ~1,200,000");
  await expect(pages.getByRole("button", { name: "12,000", exact: true })).toBeVisible();
  // An estimate is no count to read the next page by.
  expect(sent.filter((total) => total !== undefined)).toEqual([]);
});

test("reads the next page by the exact count the pager holds, and counts again at a refresh", async ({
  page,
}) => {
  const sent: unknown[] = [];
  await page.route(/\/dbselect\.v1\.DbSelectService\/GetRows\b/, async (route) => {
    sent.push(route.request().postDataJSON().total);
    await route.continue();
  });
  await openTable(page, "e2e", "customers");
  await expect(pagerRange(page)).toHaveText("1–25 of 120");
  await page.getByRole("button", { name: "Last page" }).click();
  await expect(pagerRange(page)).toHaveText("101–120 of 120");
  await expect(page.getByText("customer_120")).toBeVisible();
  expect(sent).toEqual([undefined, "120"]);
  await page.getByRole("button", { name: "Refresh rows" }).click();
  await expect.poll(() => sent).toEqual([undefined, "120", undefined]);
});

test("inserts into a table without a key, and changes and deletes none of its rows", async ({
  page,
}) => {
  await insertRoundTrip(page, "e2e", "unkeyed");
});

test("keeps the rows toolbar's controls apart: the condition box in the bar, on a row of its own in a narrower window, and what a phone has no room for under More", async ({
  page,
}) => {
  await openTable(page, "e2e", "customers");
  const bar = page.getByRole("toolbar", { name: "Rows" });
  const where = page.getByRole("textbox", { name: "WHERE clause" });
  const controls = [
    where,
    ...["Apply", "Refresh rows", "Export", "Import", "Insert", "Delete"].map((name) =>
      page.getByRole("button", { name, exact: true }),
    ),
  ];
  for (const width of [1280, 1056]) {
    await page.setViewportSize({ width, height: 800 });
    // The bar is fitted after the window is: the box is in it only where the pane holds both in one row.
    await expect(bar.getByRole("textbox", { name: "WHERE clause" })).toHaveCount(
      width === 1280 ? 1 : 0,
    );
    await expect(where).toBeVisible();
    const boxes = [];
    for (const control of controls) {
      const box = await control.boundingBox();
      expect(box).not.toBeNull();
      boxes.push(box!);
    }
    for (const [i, a] of boxes.entries()) {
      expect(a.x + a.width, `control ${i} at ${width}`).toBeLessThanOrEqual(width);
      for (const b of boxes.slice(i + 1)) {
        const apart =
          a.x + a.width <= b.x ||
          b.x + b.width <= a.x ||
          a.y + a.height <= b.y ||
          b.y + b.height <= a.y;
        expect(apart, `control ${i} at ${width}`).toBe(true);
      }
    }
  }

  // A phone keeps the condition box, Insert, and Delete in sight, and the rest one tap away.
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.getByRole("button", { name: "Import", exact: true })).toHaveCount(0);
  await expect(where).toBeVisible();
  for (const name of ["Insert", "Delete"]) {
    await expect(bar.getByRole("button", { name, exact: true })).toBeVisible();
  }
  await bar.getByRole("button", { name: "More" }).click();
  for (const name of ["Refresh rows", "Export", "Import"]) {
    await expect(page.getByRole("menuitem", { name })).toBeVisible();
  }
});

test("says that a filter matches nothing, and that a condition was refused, each with its way back", async ({
  page,
}) => {
  await openTable(page, "e2e", "customers");
  const where = page.getByRole("textbox", { name: "WHERE clause" });
  await where.fill("id < 0");
  await where.press("Enter");
  await expect(page.getByRole("heading", { name: "No rows match" })).toBeVisible();

  // The database's own words, where the rows would be, and the way back to them.
  await where.fill("no_such_column = 1");
  await where.press("Enter");
  const failure = page.getByRole("alert").filter({ hasText: "Rows could not be loaded" });
  await expect(failure).toContainText("no_such_column");
  await failure.getByRole("button", { name: "Clear filters" }).click();
  await expect(page.getByText("customer_001")).toBeVisible();
  await expect(where).toHaveValue("");
});

test("filters by a cell whose type has no = of its own, and keeps its line breaks as the box is typed in", async ({
  page,
}) => {
  await postgres(
    "DROP TABLE IF EXISTS e2e.sought",
    "CREATE TABLE e2e.sought (id int PRIMARY KEY, doc json, body text)",
    `INSERT INTO e2e.sought VALUES (1, '{"n": 1}', E'first\\nsecond'), (2, '{"n": 2}', E'first\\nsecond'), (3, '{"n": 1}', 'third')`,
  );
  await connect(page);
  await openTable(page, "e2e", "sought");
  const where = page.getByRole("textbox", { name: "WHERE clause" });
  const rows = page.getByRole("row").filter({ hasText: /first|third/ });
  const filterBy = async (row: number, text: string) => {
    await rows.nth(row).getByText(text).click({ button: "right" });
    await page.getByRole("menuitem", { name: /^Filter where .* = this$/ }).click();
  };
  await expect(rows).toHaveCount(3);
  await filterBy(0, '{"n": 1}');
  await expect(rows).toHaveCount(2);
  await expect(where).toHaveValue(`"doc"::text = '{"n": 1}'`);
  await filterBy(0, "first");
  await expect(rows).toHaveCount(1);
  await expect(where).toHaveValue(`"doc"::text = '{"n": 1}' AND "body" = 'firstsecond'`);

  await where.press("End");
  await where.pressSequentially(" OR id = 3");
  await where.press("Enter");
  await expect(rows).toHaveCount(2);
  await where.press("Home");
  await where.pressSequentially("id < 9 AND ");
  await expect(where).toHaveValue(
    `id < 9 AND "doc"::text = '{"n": 1}' AND "body" = 'firstsecond' OR id = 3`,
  );
  await where.press("Enter");
  await expect(rows).toHaveCount(2);
  await postgres("DROP TABLE e2e.sought");
});

// Nothing here is committed, so the customers the other tests read stay as they are.
test("reads a row a column a line in the cell viewer, and reaches the row's menu from it", async ({
  page,
}) => {
  await openTable(page, "e2e", "customers");
  await page.getByText("customer_001", { exact: true }).click();
  const drawer = page.locator("wa-drawer.cell-viewer");
  const row = drawer.getByRole("listbox", { name: "This row" });
  await expect(row.getByRole("option", { selected: true })).toContainText("customer_001");
  await row.getByRole("option", { name: /^id\b/ }).click();
  await expect(drawer.locator("pre")).toHaveText("1");

  // What a right click offers is here too, for a hand that has none.
  await drawer.getByRole("button", { name: "More" }).click();
  await page.getByRole("menuitem", { name: "Delete row" }).click();
  await expect(drawer).not.toBeVisible();
  const bar = pendingBar(page);
  await expect(bar.getByText("1 row deleted")).toBeVisible();
  await discardPending(page, bar);
});

test("opens a query on a table from its menu", async ({ page }) => {
  await openTable(page, "e2e", "customers");
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name: "Query this table" }).click();
  await expect(page.getByRole("textbox", { name: "SQL editor" })).toHaveText(
    'SELECT * FROM "e2e"."customers"',
  );
});

test("sorts by a column header", async ({ page }) => {
  await openTable(page, "e2e", "customers");
  await expect(page.getByText("customer_001")).toBeVisible();
  const header = page.getByRole("columnheader", { name: /^name/ });
  await header.click();
  await expect(page.getByText("customer_001")).toBeVisible();
  await header.click();
  await expect(page.getByText("customer_120")).toBeVisible();
  await expect(page.getByText("customer_001")).not.toBeVisible();
});

/** clippedCells are the structure grids' cells whose box cuts their text, each by its grid's label and its text. */
const clippedCells = (page: Page) =>
  page
    .locator("wa-data-grid.meta-grid")
    .evaluateAll((grids) =>
      grids.flatMap((grid) =>
        [...(grid.shadowRoot?.querySelectorAll<HTMLElement>('[part~="cell"]') ?? [])]
          .filter(
            (cell) =>
              cell.scrollHeight > cell.clientHeight + 1 || cell.scrollWidth > cell.clientWidth + 1,
          )
          .map((cell) => `${(grid as HTMLElement & { label: string }).label}: ${cell.textContent}`),
      ),
    );

test("shows the structure tab", async ({ page }) => {
  await openTable(page, "e2e", "customers");
  await page.getByRole("tab", { name: "Structure" }).click();
  await expect(page.getByRole("heading", { name: /Columns/ })).toBeVisible();
  // The definition holds the default too: the listing's cell is the one meant.
  await expect(
    page
      .getByRole("grid", { name: "Columns" })
      .getByText("nextval('e2e.customers_id_seq'::regclass)"),
  ).toBeVisible();
  await expect(page.getByText("customers_pkey").first()).toBeVisible();
  await expect(page.getByText("primary key", { exact: true })).toBeVisible();
  await expect(page.getByText(/CREATE TABLE "e2e"."customers"/)).toBeVisible();

  // A row grows to its wrapped text, so a long definition reads whole.
  const indexes = page.getByRole("grid", { name: "Indexes" });
  for (const width of [1600, 900]) {
    await page.setViewportSize({ width, height: 800 });
    await expect.poll(() => clippedCells(page), { message: `at ${width}` }).toEqual([]);
  }
  const line = await indexes.getByRole("row").first().boundingBox();
  const wrapped = await indexes
    .getByRole("row")
    .filter({ hasText: "customers_pkey" })
    .boundingBox();
  expect(wrapped!.height).toBeGreaterThan(line!.height * 1.5);
});

test("filters the catalog", async ({ page }) => {
  const nav = page.getByRole("navigation", { name: "Database catalog" });
  await expect(nav.getByText("e2e", { exact: true })).toBeVisible();
  // The query tab's editor takes focus as it mounts: text typed before then lands in it.
  await expect(page.getByRole("textbox", { name: "SQL editor" })).toBeFocused();
  const filter = page.getByPlaceholder("Filter…");
  await filter.fill("cust");
  await expect(nav.getByText("customers", { exact: true }).first()).toBeVisible();
  await expect(nav.getByText("scratch", { exact: true })).not.toBeVisible();
  await filter.fill("no-such-table");
  await expect(nav.getByText("Nothing matches.")).toBeVisible();
});

test("stages edits, a new row, and a deletion, and commits them", async ({ page }) => {
  await editRoundTrip(page, "e2e", "editable");
});

// Nothing here is committed, so the customers the other tests read stay as they are.
test("keeps pending changes across tabs, and takes them back", async ({ page }) => {
  await openTable(page, "e2e", "customers");
  const bar = pendingBar(page);
  await stageEdit(page, "customer_001", "renamed");
  await page.getByText("customer_002", { exact: true }).click({ button: "right" });
  await page.getByRole("menuitem", { name: "Delete row" }).click();
  await expect(bar.getByText("2 pending changes", { exact: true })).toBeVisible();
  await expect(bar.getByText("1 row edited · 1 row deleted")).toBeVisible();

  const tabs = page.getByRole("navigation", { name: "Open tabs" });
  await openTable(page, "e2e", "editable");
  await expect(bar).not.toBeVisible();
  await tabs.getByRole("link", { name: "e2e.customers 2 pending changes" }).click();
  await expect(page.getByText("renamed", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Next page" }).click();
  await expect(page.getByText("customer_026")).toBeVisible();
  await expect(bar.getByText("2 pending changes", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Previous page" }).click();

  await page.getByText("customer_002", { exact: true }).click({ button: "right" });
  await expect(page.getByRole("menuitem", { name: "Edit value…" })).not.toBeVisible();
  await page.getByRole("menuitem", { name: "Keep row" }).click();
  await expect(bar.getByText("1 pending change", { exact: true })).toBeVisible();

  await tabs.getByRole("button", { name: "Close e2e.customers" }).click();
  const dialog = page.locator("wa-dialog[open]");
  await expect(dialog.getByText("1 pending change of this table will be lost.")).toBeVisible();
  await dialog.getByRole("button", { name: "Cancel" }).click();

  await discardPending(page, bar);
  await expect(page.getByText("customer_001", { exact: true })).toBeVisible();
  await expect(tabs.getByRole("link", { name: "e2e.customers", exact: true })).toBeVisible();
});

test("commits the deletion of a referenced row with its dependents after a preview", async ({
  page,
}) => {
  await cascadeRoundTrip(page, "e2e", "editable", "dependents", 3);
  await expect(committed(page, 1).filter({ hasText: ": 3 rows across 2 tables" })).toBeVisible();
});

test("shows what a trigger made of an edit once it is committed", async ({ page }) => {
  await postgres(
    "DROP TABLE IF EXISTS e2e.shouting",
    "CREATE TABLE e2e.shouting (id serial PRIMARY KEY, label text NOT NULL)",
    "INSERT INTO e2e.shouting (label) VALUES ('first')",
    `CREATE OR REPLACE FUNCTION e2e.shout() RETURNS trigger LANGUAGE plpgsql AS
      'BEGIN NEW.label = upper(NEW.label) || TG_OP; RETURN NEW; END'`,
    `CREATE TRIGGER shout BEFORE INSERT OR UPDATE ON e2e.shouting
      FOR EACH ROW EXECUTE FUNCTION e2e.shout()`,
  );
  try {
    await connect(page);
    await openTable(page, "e2e", "shouting");
    await stageEdit(page, "first", "edited");
    await pendingBar(page).getByRole("button", { name: "Commit", exact: true }).click();
    await expect(committed(page, 1)).toBeVisible();
    await expect(page.getByText("EDITEDUPDATE", { exact: true })).toBeVisible();
    await expect(page.getByText("edited", { exact: true })).toHaveCount(0);
  } finally {
    await postgres("DROP TABLE e2e.shouting", "DROP FUNCTION e2e.shout()");
  }
});

test("undoes a commit, and leaves a row changed since as it is", async ({ page }) => {
  const rows = () => postgres("SELECT id, label, qty FROM e2e.undoing ORDER BY id");
  await postgres(
    "DROP TABLE IF EXISTS e2e.undoing",
    "CREATE TABLE e2e.undoing (id serial PRIMARY KEY, label text NOT NULL, qty numeric)",
    "INSERT INTO e2e.undoing (label, qty) VALUES ('first', 1.50), ('second', 2), ('third', 3)",
  );
  const before = await rows();
  try {
    await connect(page);
    await openTable(page, "e2e", "undoing");
    const more = page.getByRole("toolbar", { name: "Rows" }).getByRole("button", { name: "More" });
    const undo = page.getByRole("menuitem", { name: "Undo commit" });
    await more.click();
    await expect(undo).toHaveAttribute("aria-disabled", "true");
    await page.keyboard.press("Escape");

    const bar = pendingBar(page);
    const commit = bar.getByRole("button", { name: "Commit", exact: true });
    const last = page.getByRole("region", { name: "Last commit" });
    const change = async () => {
      await stageEdit(page, "first", "edited");
      const second = page.getByRole("row").filter({ hasText: "second" });
      await second.getByText("second", { exact: true }).click({ button: "right" });
      await page.getByRole("menuitem", { name: "Delete row" }).click();
      await commit.click();
      await expect(committed(page, 2)).toBeVisible();
      await expect(page.getByText("second", { exact: true })).toHaveCount(0);
    };

    // Staged, an undo has written nothing. Committed, the table is as it was.
    await change();
    await expect(last).toContainText("Undo is kept until you disconnect.");
    const changed = await rows();
    await last.getByRole("button", { name: "Undo commit" }).click();
    await expect(bar.getByText("2 pending changes", { exact: true })).toBeVisible();
    await expect(bar).toContainText("Nothing is written until you commit them.");
    await expect(page.getByText("second", { exact: true })).toBeVisible();
    expect(await rows()).toEqual(changed);
    await commit.click();
    await expect(committed(page, 2)).toBeVisible();
    expect(await rows()).toEqual(before);

    // A row changed once the undo is staged refuses the commit, and nothing of it is written.
    await change();
    await last.getByRole("button", { name: "Undo commit" }).click();
    await expect(bar.getByText("2 pending changes", { exact: true })).toBeVisible();
    await postgres("UPDATE e2e.undoing SET qty = 9 WHERE id = 1");
    const theirs = await rows();
    await commit.click();
    await expect(bar.getByText("Nothing was changed")).toBeVisible();
    await expect(bar).toContainText("id = 1");
    expect(await rows()).toEqual(theirs);

    // Staged again, it is left out, and the rest is put back.
    await discardPending(page, bar);
    await last.getByRole("button", { name: "Undo commit" }).click();
    await expect(bar).toContainText("These undo 1 of the 2 changes committed");
    await expect(bar.getByRole("cell", { name: "id = 1", exact: true })).toBeVisible();
    await commit.click();
    await expect(committed(page, 1)).toBeVisible();
    expect(await rows()).toEqual([{ id: 1, label: "edited", qty: "9" }, ...before.slice(1)]);

    // Only the first row is left to undo of that commit, and nothing can put it back.
    await last.getByRole("button", { name: "Dismiss" }).click();
    await expect(last).toHaveCount(0);
  } finally {
    await postgres("DROP TABLE e2e.undoing");
  }
});

test("a connection that confirms writes shows a commit's statements, and commits only once confirmed", async ({
  page,
}) => {
  await connect(page, { confirmWrites: true });
  await openTable(page, "e2e", "editable");
  const held = () =>
    postgres("SELECT label FROM e2e.editable WHERE label IN ('held', 'confirmed')");
  await stageEdit(page, "held", "confirmed");
  const bar = pendingBar(page);
  await bar.getByRole("button", { name: "Commit", exact: true }).click();

  const ask = openDialog(page, "Commit 1 pending change");
  await expect(ask.getByRole("list", { name: "What will run" }).getByRole("listitem")).toHaveText([
    /^UPDATE "e2e"\."editable" SET "label" = 'confirmed' WHERE "id" = \d+;$/,
  ]);
  await ask.getByRole("button", { name: "Cancel" }).click();
  await expect(ask).toHaveCount(0);
  await expect(bar.getByText("1 pending change", { exact: true })).toBeVisible();
  expect(await held()).toEqual([{ label: "held" }]);

  await page.keyboard.press("ControlOrMeta+s");
  await ask.getByRole("button", { name: "Commit", exact: true }).click();
  await expect(committed(page, 1)).toBeVisible();
  await expect(bar).not.toBeVisible();
  expect(await held()).toEqual([{ label: "confirmed" }]);
});

test("imports a CSV file, and keeps nothing of one the database refuses", async ({ page }) => {
  await importRoundTrip(page, "e2e", "imports");
});

test("imports JSON, an object per line, with a column chosen by hand", async ({ page }) => {
  await openTable(page, "e2e", "imports");
  await page.getByRole("button", { name: "Import", exact: true }).click();
  const dialog = page.locator("wa-dialog[open]");
  await dialog.locator("wa-file-input input[type=file]").setInputFiles({
    name: "rows.jsonl",
    mimeType: "application/json",
    buffer: Buffer.from('{"name": "json-a", "qty": 7}\n{"name": "json-b", "qty": null}\n'),
  });
  // Nothing of the table is named name: the import waits for a column.
  await expect(dialog.getByRole("button", { name: "Import", exact: true })).toBeEnabled();
  const target = dialog.getByRole("combobox", { name: "name", exact: true });
  await expect(target).toHaveValue("Leave out");
  await target.click();
  await page.getByRole("option", { name: "label", exact: true }).click();
  await expect(dialog.getByRole("cell", { name: "json-a" }).last()).toBeVisible();
  await dialog.getByRole("button", { name: "Import", exact: true }).click();
  await expect(toast(page, "Imported 2 rows")).toBeVisible();
  await expect(page.getByText("json-a")).toBeVisible();
});

test("says the rows are in the table when the answer to an import's commit is lost", async ({
  page,
}) => {
  await openTable(page, "e2e", "imports");
  await page.getByRole("button", { name: "Import", exact: true }).click();
  const dialog = page.locator("wa-dialog[open]");
  await chooseFile(page, "lost.csv", "label,qty\nlost-a,1\nlost-b,2\n");
  await expect(dialog.getByRole("cell", { name: "lost-a" }).last()).toBeVisible();
  // The server commits, and the page never hears of it.
  await page.route(/DbSelectService\/CommitImport$/, async (route) => {
    await route.fetch();
    await route.abort();
  });
  const start = dialog.getByRole("button", { name: "Import", exact: true });
  await start.click();
  await expect(dialog.getByText("The rows are in the table")).toBeVisible();
  await expect(dialog.getByText("2 rows of the file were imported before")).toBeVisible();
  await expect(dialog.getByText("Nothing was imported")).toHaveCount(0);
  await expect(dialog.getByRole("button", { name: "Try again" })).toHaveCount(0);
  await expect(start).toBeDisabled();
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(page.getByRole("row").filter({ hasText: "lost-b" })).toBeVisible();
});

test("says rows may be in the table when no answer comes at all", async ({ page }) => {
  await openTable(page, "e2e", "imports");
  await page.getByRole("button", { name: "Import", exact: true }).click();
  const dialog = page.locator("wa-dialog[open]");
  await chooseFile(page, "gone.csv", "label,qty\ngone-a,1\n");
  await expect(dialog.getByRole("cell", { name: "gone-a" }).last()).toBeVisible();
  await page.route(/DbSelectService\/(CommitImport|CancelImport)$/, (route) => route.abort());
  await dialog.getByRole("button", { name: "Import", exact: true }).click();
  await expect(dialog.getByText("Rows may be in the table")).toBeVisible();
  await expect(dialog.getByText("dbSelect could not learn how the import ended")).toBeVisible();
  await page.unroute(/DbSelectService\/(CommitImport|CancelImport)$/);
});

test("says how many rows an import kept where a trigger skipped some", async ({ page }) => {
  await postgres(
    "DROP TABLE IF EXISTS e2e.skipping",
    "CREATE TABLE e2e.skipping (id int PRIMARY KEY)",
    `CREATE OR REPLACE FUNCTION e2e.skip_even() RETURNS trigger LANGUAGE plpgsql AS
      'BEGIN IF NEW.id % 2 = 0 THEN RETURN NULL; END IF; RETURN NEW; END'`,
    `CREATE TRIGGER skip_even BEFORE INSERT ON e2e.skipping
      FOR EACH ROW EXECUTE FUNCTION e2e.skip_even()`,
  );
  try {
    await connect(page);
    await openTable(page, "e2e", "skipping");
    await page.getByRole("button", { name: "Import", exact: true }).click();
    const dialog = page.locator("wa-dialog[open]");
    await chooseFile(page, "skipped.csv", "id\n1\n2\n4\n");
    await expect(dialog.getByRole("cell", { name: "4" }).last()).toBeVisible();
    await dialog.getByRole("button", { name: "Import", exact: true }).click();
    await expect(toast(page, "Imported 1 row of the file's 3.")).toBeVisible();
  } finally {
    await postgres("DROP TABLE e2e.skipping", "DROP FUNCTION e2e.skip_even()");
  }
});

test("imports a column that only a row far into the file has", async ({ page }) => {
  await openTable(page, "e2e", "imports");
  await page.getByRole("button", { name: "Import", exact: true }).click();
  const dialog = page.locator("wa-dialog[open]");
  const lines = [
    { label: "late-a" },
    { label: "late-b", note: "x".repeat(300_000) },
    { label: "late-c", qty: 77 },
  ];
  await chooseFile(page, "late.jsonl", lines.map((line) => JSON.stringify(line)).join("\n"));
  await expect(dialog.getByRole("cell", { name: "late-a" }).last()).toBeVisible();
  await dialog.getByRole("button", { name: "Import", exact: true }).click();
  await expect(toast(page, "Imported 3 rows")).toBeVisible();
  await expect(page.getByRole("row").filter({ hasText: "late-c" })).toContainText("77");
});

test("refuses a file that isn't in UTF-8 until its encoding is chosen", async ({ page }) => {
  await openTable(page, "e2e", "imports");
  await page.getByRole("button", { name: "Import", exact: true }).click();
  const dialog = page.locator("wa-dialog[open]");
  await dialog.locator("wa-file-input input[type=file]").setInputFiles({
    name: "excel.csv",
    mimeType: "text/csv",
    buffer: Buffer.from("label,qty\ncafé crème,81\n", "latin1"),
  });
  await expect(dialog.getByText("This file isn't in UTF-8")).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Import", exact: true })).toBeDisabled();
  await dialog.getByRole("combobox", { name: "Encoding" }).click();
  await page.getByRole("option", { name: "Windows-1252", exact: true }).click();
  await expect(dialog.getByRole("cell", { name: "café crème" }).last()).toBeVisible();
  await dialog.getByRole("button", { name: "Import", exact: true }).click();
  await expect(toast(page, "Imported 1 row")).toBeVisible();
  await expect(page.getByRole("row").filter({ hasText: "café crème" })).toContainText("81");
});

test("edits a JSON value in the editor, which refuses what is not JSON", async ({ page }) => {
  await openTable(page, "e2e", "documents");
  const row = page.getByRole("row").filter({ hasText: "to-edit" });
  await row.getByText("9007199254740993").click();
  const drawer = page.locator("wa-drawer.cell-viewer");
  const value = drawer.getByRole("textbox", { name: "doc" });
  // Read, the value is laid out, and its id keeps the digits a double would round.
  await expect(value).toHaveAttribute("aria-readonly", "true");
  await expect(drawer.locator(".cm-line")).toHaveCount(7);
  await expect(value).toContainText('"id": 9007199254740993,');

  // An edit starts from the text as the database holds it.
  await drawer.getByRole("button", { name: "Edit" }).click();
  await expect(value).toHaveText('{"id": 9007199254740993, "tags": ["a", "b"]}');
  const save = drawer.getByRole("button", { name: "Save" });
  await value.click();
  await page.keyboard.press("ControlOrMeta+End");
  await page.keyboard.press("Backspace");
  await expect(drawer.getByText('Line 1, column 44: Expected "," or "}".')).toBeVisible();
  await expect(drawer.locator(".cm-error-mark")).toBeVisible();
  await expect(save).toBeDisabled();
  await expect(drawer.getByRole("button", { name: "Format" })).toBeDisabled();

  await page.keyboard.insertText(', "price": 1.10}');
  await expect(drawer.getByText(/^Line \d+, column/)).toHaveCount(0);
  await drawer.getByRole("button", { name: "Format" }).click();
  await expect(drawer.locator(".cm-line")).toHaveCount(8);
  await page.keyboard.press("ControlOrMeta+z");
  await expect(drawer.locator(".cm-line")).toHaveCount(1);
  await drawer.getByRole("button", { name: "Compact" }).click();
  await expect(value).toHaveText('{"id":9007199254740993,"tags":["a","b"],"price":1.10}');
  await save.click();

  const bar = pendingBar(page);
  await bar.getByRole("button", { name: "SQL" }).click();
  await expect(bar.getByLabel("Statements of the pending changes")).toContainText(
    `'{"id":9007199254740993,"tags":["a","b"],"price":1.10}'`,
  );
  await bar.getByRole("button", { name: "Commit", exact: true }).click();
  await expect(committed(page, 1)).toBeVisible();
  await expect(
    row.getByText('{"id": 9007199254740993, "tags": ["a", "b"], "price": 1.10}'),
  ).toBeVisible();
});

// Nothing here is committed: the row is the one the other specs read.
test("offers a text column's JSON in the editor, and a new row's", async ({ page }) => {
  await openTable(page, "e2e", "documents");
  await page.getByText('{"kind":"note","n":[1,2]}', { exact: true }).click();
  const drawer = page.locator("wa-drawer.cell-viewer");
  const json = drawer.getByRole("switch", { name: "JSON" });
  await expect(json).toBeChecked();
  await expect(drawer.getByRole("textbox", { name: "body" })).toContainText('"kind": "note",');
  await json.press("Space");
  await expect(drawer.locator("pre")).toHaveText('{"kind":"note","n":[1,2]}');
  await expect(drawer.getByRole("button", { name: "Format" })).toHaveCount(0);

  // Another cell starts from what its own value holds: words are no JSON.
  await drawer.getByRole("button", { name: "Previous row" }).click();
  await expect(drawer.locator("pre")).toHaveText("plain words");
  await expect(json).not.toBeChecked();
  await drawer.getByRole("button", { name: "Next row" }).click();
  await expect(json).toBeChecked();
  await page.keyboard.press("Escape");

  await page.getByRole("button", { name: "Insert", exact: true }).click();
  const insert = page.locator("wa-drawer").filter({ hasText: "Insert into e2e.documents" });
  await insert.locator("wa-textarea").first().getByRole("textbox").fill("made");
  await insert.getByRole("combobox", { name: "How doc is filled" }).click();
  await page.getByRole("option", { name: "Value", exact: true }).click();
  const add = insert.getByRole("button", { name: "Insert row" });
  await expect(insert.getByText("Line 1, column 1: Expected a value.")).toBeVisible();
  await expect(add).toBeDisabled();
  await insert.getByRole("textbox", { name: "doc value" }).click();
  await page.keyboard.insertText('{"n": [1, 2');
  await expect(insert.getByText('Line 1, column 12: Expected "," or "]".')).toBeVisible();
  await page.keyboard.insertText("]}");
  await add.click();
  const bar = pendingBar(page);
  await bar.getByRole("button", { name: "SQL" }).click();
  await expect(bar.getByLabel("Statements of the pending changes")).toContainText(
    `VALUES ('made', '{"n": [1, 2]}', NULL)`,
  );
});

test("changes a table's structure, renames it, and drops it", async ({ page }) => {
  await structureRoundTrip(page, "e2e", "shaped", { type: "text", rollsBack: true, alters: true });
});

test("imports a JSON file into a new table", async ({ page }) => {
  await importJSONIntoNewTable(page, "e2e", "from_json");
  await page.getByRole("tab", { name: "Structure" }).click();
  await dropTable(page, "e2e", "from_json");
});

test("imports a CSV file into a new table, and leaves none where a row is refused", async ({
  page,
}) => {
  await importIntoNewTable(page, "e2e", "from_file");
  await page.getByRole("tab", { name: "Structure" }).click();
  await dropTable(page, "e2e", "from_file");
});

test("types a new table's columns by every row of the file, and by what an empty field is", async ({
  page,
}) => {
  await page.getByRole("button", { name: "New table" }).click();
  const dialog = page.locator("wa-dialog[open]");
  await dialog.getByRole("button", { name: "Columns from a file" }).click();
  // The last row is past the start of the file, which its layout is taken from.
  const rows = Array.from({ length: 40_000 }, (_, i) => `${i},${i},\n`).join("");
  await chooseFile(page, "Late rows.csv", `id,amount,extra\n${rows}40000,1.25,x\n`);
  await expect(dialog.getByRole("textbox", { name: "Table name" })).toHaveValue("Late_rows");
  const type = (n: number) => dialog.getByRole("textbox", { name: `Type of column ${n}` });
  await expect(type(2)).toHaveValue("numeric");
  await expect(type(3)).toHaveValue("text");
  await expect(dialog.getByText("every value of the file's 40,001 rows")).toBeVisible();

  // A type written by hand stays, and a column removed is left out.
  await type(2).fill("double precision");
  await flip(page, "Empty fields are NULL");
  await expect(type(2)).toHaveValue("double precision");
  await dialog.getByRole("button", { name: "Remove column 3" }).click();
  await expect(dialog.getByRole("columnheader", { name: "extra" })).toHaveCount(0);

  // A file taken away takes its columns with it.
  await dialog
    .locator("wa-file-input")
    .getByRole("button", { name: /^Remove/ })
    .click();
  await expect(type(2)).toHaveCount(0);
  await expect(dialog.getByRole("button", { name: "Create and import" })).toBeDisabled();
});

test("creates a table from the catalog, with its statement shown", async ({ page }) => {
  await page.getByRole("button", { name: "New table" }).click();
  const dialog = page.locator("wa-dialog[open]");
  const create = dialog.getByRole("button", { name: "Create table" });
  await expect(create).toBeDisabled();
  await dialog.getByRole("combobox", { name: "Schema" }).click();
  await page.getByRole("option", { name: "e2e", exact: true }).click();
  await dialog.getByRole("textbox", { name: "Table name" }).fill("made");
  await dialog.getByRole("button", { name: "Add column" }).click();
  await dialog.getByRole("textbox", { name: "Name of column 2" }).fill("label");
  await dialog.getByRole("textbox", { name: "Type of column 2" }).fill("text");
  await dialog.getByRole("textbox", { name: "Default of column 2" }).fill("'new'");
  const statement = dialog.getByLabel("Statement");
  await expect(statement).toContainText('CREATE TABLE "e2e"."made"');
  await expect(statement).toContainText("\"label\" text DEFAULT 'new'");
  await expect(statement).toContainText('PRIMARY KEY ("id")');
  await create.click();
  await expect(toast(page, "Created e2e.made")).toBeVisible();
  await page.waitForURL(/\/t\/e2e\/made$/);
  await page.getByRole("tab", { name: "Structure" }).click();
  await expect(
    page.getByRole("grid", { name: "Columns" }).getByText("label", { exact: true }),
  ).toBeVisible();

  await dropTable(page, "e2e", "made");
});
