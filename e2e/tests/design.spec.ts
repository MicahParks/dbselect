import { expect, test, type Locator, type Page } from "@playwright/test";

import {
  connect,
  connectionMenu,
  downloaded,
  expectAccessible,
  exportChart,
  flip,
  pick,
  postgres,
  toast,
  withSchemas,
} from "./helpers";

/** designing opens a schema's diagram from the connection menu and turns Design on. */
async function designing(page: Page, schema: string, options?: Parameters<typeof connect>[1]) {
  await connect(page, options);
  await connectionMenu(page, "ER diagram");
  await pick(page, "Schema", schema);
  await page.waitForURL(new RegExp(`/er/${schema}$`));
  // Until this schema is drawn, the switch on the page is the last one's.
  const drawn = page.getByRole("group", { name: `ER diagram of ${schema}` });
  await expect(drawn.or(page.getByRole("heading", { name: `No tables in ${schema}` }))).toBeVisible(); // prettier-ignore
  await flip(page, "Design");
  return drawn;
}

const panel = (page: Page) => page.getByRole("complementary", { name: "Table design" });
const bar = (page: Page) => page.getByRole("region", { name: "Pending diagram changes" });
const box = (diagram: Locator, name: string) => diagram.locator(`[data-table="${name}"]`);

/** keysOf are a schema's foreign keys as PostgreSQL has them: "a.b_id > b.id". */
async function keysOf(schema: string) {
  const rows = await postgres(`
    SELECT r.relname || '.' || a.attname || ' > ' || f.relname || '.' || g.attname AS key
    FROM pg_constraint c
    JOIN pg_class r ON r.oid = c.conrelid JOIN pg_class f ON f.oid = c.confrelid
    JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
    JOIN pg_attribute g ON g.attrelid = c.confrelid AND g.attnum = c.confkey[1]
    WHERE c.contype = 'f' AND c.connamespace = '${schema}'::regnamespace ORDER BY 1`);
  return rows.map((r) => r.key);
}

/** columnsOf are a table's columns as PostgreSQL has them, each with its type and whether it takes no NULL. */
async function columnsOf(schema: string, table: string) {
  const rows = await postgres(`
    SELECT a.attname || ' ' || format_type(a.atttypid, a.atttypmod) || CASE WHEN a.attnotnull THEN ' not null' ELSE '' END AS c
    FROM pg_attribute a JOIN pg_class r ON r.oid = a.attrelid
    WHERE r.relnamespace = '${schema}'::regnamespace AND r.relname = '${table}' AND a.attnum > 0 AND NOT a.attisdropped
    ORDER BY a.attnum`);
  return rows.map((r) => r.c);
}

/** drag draws a key from a column's handle to a box, or to a row of it. */
async function drag(page: Page, from: Locator, to: Locator) {
  await from.hover();
  await from.locator(".er-handle-dot").hover();
  await page.mouse.down();
  const end = (await to.boundingBox())!;
  await page.mouse.move(end.x + end.width / 2, end.y + end.height / 2, { steps: 8 });
  await page.mouse.up();
}

test("two tables and a foreign key drawn by pointer are staged, shown as SQL, and applied in one transaction", async ({
  page,
}) => {
  await withSchemas("", async (schema) => {
    await designing(page, schema);
    await expect(page.getByRole("heading", { name: `No tables in ${schema}` })).toBeVisible();
    await page.getByRole("button", { name: "Add table" }).last().click();
    const diagram = page.getByRole("group", { name: `ER diagram of ${schema}` });

    const name = panel(page).getByLabel("Table name");
    await expect(name).toBeFocused();
    await page.keyboard.type("authors");
    await expect(box(diagram, "authors")).toContainText("NEW");
    await panel(page).getByLabel("Name of new column").fill("name");
    await panel(page).getByLabel("Type of name").fill("text");

    // A double click on paper puts a table there.
    const canvas = (await diagram.boundingBox())!;
    await page.mouse.dblclick(canvas.x + canvas.width - 90, canvas.y + 60);
    await expect(name).toBeFocused();
    await page.keyboard.type("books");
    await panel(page).getByLabel("Name of new column").fill("author_id");
    await panel(page).getByLabel("Type of author_id").fill("integer");

    await drag(page, box(diagram, "books").getByRole("button", { name: /^Column author_id/ }), box(diagram, "authors")); // prettier-ignore
    await expect(panel(page).getByText("author_id → authors (id)", { exact: true })).toBeVisible();
    await expect(diagram.getByRole("button", { name: /^New key: books/ })).toBeVisible();
    await expect(bar(page)).toContainText("3 pending changes");
    await expect(bar(page)).toContainText("2 new tables · 1 key");

    await bar(page).getByRole("button", { name: "SQL", exact: true }).click();
    const sql = bar(page).getByLabel("Statements of the pending diagram changes");
    await expect(sql).toContainText("CREATE TABLE");
    expect(await keysOf(schema)).toEqual([]);

    await bar(page).getByRole("button", { name: "Apply", exact: true }).click();
    await expect(toast(page, "Applied 3 structure changes")).toBeVisible();
    await expect(bar(page)).toHaveCount(0);
    expect(await keysOf(schema)).toEqual(["books.author_id > authors.id"]);
    expect(await columnsOf(schema, "books")).toEqual(["id integer not null", "author_id integer"]);
    // What was staged is the database's own now, drawn without a mark.
    await expect(box(diagram, "books")).toBeVisible();
    await expect(box(diagram, "books")).not.toContainText("NEW");
  });
});

test("two tables and a foreign key are drawn by the keyboard alone and applied", async ({
  page,
}) => {
  await withSchemas("", async (schema) => {
    await designing(page, schema);
    await page.getByRole("button", { name: "Add table" }).last().focus();
    await page.keyboard.press("Enter");
    await expect(panel(page).getByLabel("Table name")).toBeFocused();
    await page.keyboard.type("authors");
    await page.keyboard.press("Escape");

    // Escape closes the form and the box has the keyboard: N adds the next table.
    const diagram = page.getByRole("group", { name: `ER diagram of ${schema}` });
    await expect(diagram.getByRole("button", { name: "Design authors, new" })).toBeFocused();
    await page.keyboard.press("n");
    await expect(panel(page).getByLabel("Table name")).toBeFocused();
    await expect(panel(page).getByLabel("Table name")).toHaveValue("new_table");
    await page.keyboard.type("books");
    await panel(page).getByLabel("Name of new column").focus();
    await page.keyboard.type("author_id");
    await page.keyboard.press("Enter");
    await page.keyboard.type("integer");
    await expect(panel(page).getByLabel("Type of author_id")).toHaveValue("integer");
    await page.keyboard.press("Escape");

    // Down goes through the box's columns, F draws a key, and a table's name aims it.
    await expect(diagram.getByRole("button", { name: "Design books, new" })).toBeFocused();
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("f");
    const status = page.getByRole("status").filter({ hasText: "Foreign key from" });
    await expect(status).toContainText("Foreign key from books.author_id. Arrow keys");
    await page.keyboard.type("au");
    await expect(status).toContainText("Foreign key from books.author_id to authors.");
    await page.keyboard.press("Escape");
    await expect(status).toHaveCount(0);
    await expect(bar(page)).toContainText("2 pending changes");
    await page.keyboard.press("f");
    await page.keyboard.type("a");
    await page.keyboard.press("Enter");
    await expect(bar(page)).toContainText("3 pending changes");

    await page.keyboard.press("Control+s");
    await expect(toast(page, "Applied 3 structure changes")).toBeVisible();
    expect(await keysOf(schema)).toEqual(["books.author_id > authors.id"]);
  });
});

const shop = `
  CREATE TABLE SRC.customers (id bigint PRIMARY KEY, email text NOT NULL);
  CREATE TABLE SRC.orders (id bigint PRIMARY KEY, customer_id bigint CONSTRAINT orders_customer REFERENCES SRC.customers, total integer);
  CREATE TABLE SRC.lines (id bigint PRIMARY KEY, order_id bigint CONSTRAINT lines_order REFERENCES SRC.orders);`;

test("a table's changes are staged in the diagram and its Structure tab alike, undone and redone, and outlive a tab and Design", async ({
  page,
}) => {
  await withSchemas(shop, async (schema) => {
    const diagram = await designing(page, schema);
    await expect(box(diagram, "orders")).toContainText("total");
    const others = () =>
      box(diagram, "customers").evaluate((el) => el.parentElement!.getAttribute("transform"));
    const place = await others();

    await diagram.getByRole("button", { name: "Design orders" }).click();
    await panel(page).getByLabel("Type of total").fill("bigint");
    await panel(page).getByLabel("Name of new column").fill("note");
    await panel(page).getByLabel("Type of note").fill("text");
    await panel(page).getByLabel("Name of customer_id").fill("buyer_id");
    await expect(bar(page)).toContainText("3 pending changes");
    await expect(box(diagram, "orders")).toContainText("CHANGED");
    await expect(box(diagram, "orders").getByRole("button", { name: "Column note text, new" })).toBeAttached(); // prettier-ignore
    expect(await others()).toBe(place);

    // A name another column has is refused in the field, and staged nowhere.
    await panel(page).getByLabel("Name of note").fill("id");
    await expect(panel(page).getByText("orders already has a column named id.")).toBeVisible();
    await panel(page).getByLabel("Type of note").focus();
    await expect(panel(page).getByLabel("Name of note")).toHaveValue("note");

    // What a field was typed is one step.
    await page.getByRole("button", { name: "Undo", exact: true }).click();
    await expect(box(diagram, "orders")).toContainText("customer_id");
    await diagram.focus();
    await page.keyboard.press("Control+z");
    await page.keyboard.press("Control+z");
    await expect(bar(page)).toContainText("1 pending change");
    await page.keyboard.press("Control+Shift+z");
    await page.keyboard.press("Control+Shift+z");
    await page.keyboard.press("Control+Shift+z");
    await expect(bar(page)).toContainText("3 pending changes");

    await panel(page).getByRole("button", { name: "Open table" }).click();
    await page.getByRole("tab", { name: "Structure" }).click();
    const structure = page.getByRole("region", { name: "Pending structure changes" });
    await expect(structure).toContainText("3 pending changes");
    await page.getByRole("link", { name: `${schema} diagram` }).click();
    await expect(page.getByRole("switch", { name: "Design" })).toBeChecked();
    await expect(bar(page)).toContainText("3 pending changes");
    await flip(page, "Design");
    await expect(diagram.getByRole("link", { name: "Open orders" })).toBeVisible();
    await expect(bar(page)).toContainText("3 pending changes");

    const download = page.waitForEvent("download");
    await bar(page).getByRole("button", { name: "Save as SQL…" }).click();
    const file = await downloaded(download);
    expect(file.name).toBe("schema-changes.sql");
    expect(file.bytes.toString("utf8")).toContain("ALTER TABLE");
    await expect(
      toast(page, "Saved 3 statements to schema-changes.sql. Nothing was applied."),
    ).toBeVisible();
    await expect(bar(page)).toContainText("3 pending changes");

    await bar(page).getByRole("button", { name: "Apply", exact: true }).click();
    await expect(toast(page, "Applied 3 structure changes")).toBeVisible();
    expect(await columnsOf(schema, "orders")).toEqual([
      "id bigint not null",
      "buyer_id bigint",
      "total bigint",
      "note text",
    ]);
  });
});

test("a dropped table is named with the keys that go with it, and dropped once that is confirmed", async ({
  page,
}) => {
  await withSchemas(shop, async (schema) => {
    const diagram = await designing(page, schema, { confirmWrites: true });
    await diagram.getByRole("button", { name: "Design orders" }).focus();
    await page.keyboard.press("Delete");
    await expect(box(diagram, "orders")).toContainText("DROPPED");
    await expect(diagram.getByRole("button", { name: /^Dropped key: lines_order/ })).toBeVisible();
    await diagram.getByRole("button", { name: "Design orders, dropped" }).click();
    await expect(panel(page).getByRole("list", { name: "Dropped with it" })).toHaveText("lines_order of lines"); // prettier-ignore
    await panel(page).getByRole("button", { name: "Keep table" }).click();
    await expect(bar(page)).toHaveCount(0);
    await panel(page).getByRole("button", { name: "Drop table" }).click();
    await expect(bar(page)).toContainText("1 dropped table · 1 key");

    await bar(page).getByRole("button", { name: "Apply", exact: true }).click();
    // Typing the table's name is the one confirm, whatever the connection asks.
    const ask = page.locator("wa-dialog[open]");
    await expect(ask.getByRole("list", { name: "What is dropped" })).toContainText("table orders");
    const go = ask.getByRole("button", { name: "Apply", exact: true });
    await expect(go).toBeDisabled();
    await ask.getByRole("textbox", { name: "Type orders to drop it and every row in it" }).fill("orders"); // prettier-ignore
    await go.click();
    await expect(toast(page, "Applied 2 structure changes")).toBeVisible();
    expect(await columnsOf(schema, "orders")).toEqual([]);
    expect(await keysOf(schema)).toEqual([]);
    expect(await columnsOf(schema, "lines")).toHaveLength(2);
  });
});

test("a table the database changed since is refused by name, and what no longer fits is marked and taken back", async ({
  page,
}) => {
  await withSchemas(shop, async (schema) => {
    const diagram = await designing(page, schema);
    await diagram.getByRole("button", { name: "Design orders" }).click();
    await panel(page).getByLabel("Type of total").fill("bigint");
    await panel(page).getByLabel("Name of new column").fill("note");
    await panel(page).getByLabel("Type of note").fill("text");
    await postgres(`ALTER TABLE ${schema}.orders ADD COLUMN placed timestamptz, DROP COLUMN total`);

    await bar(page).getByRole("button", { name: "Apply", exact: true }).click();
    const changed = page.locator(".er-changed");
    await expect(changed).toContainText(`${schema} changed in the database`);
    await expect(changed).toContainText(
      "1 of your 2 pending changes no longer fits and is marked.",
    );
    await expect(changed).toContainText("Nothing was applied.");
    await expect(changed.getByRole("listitem")).toHaveText("orders: column total, column placed changed"); // prettier-ignore
    expect(await columnsOf(schema, "orders")).not.toContain("note text");
    await expect(box(diagram, "orders")).toContainText("NO LONGER FITS");
    await expect(bar(page).getByRole("button", { name: "Save as SQL…" })).toBeDisabled();
    await expect(bar(page).getByRole("button", { name: "Apply", exact: true })).toBeDisabled();

    await changed.getByRole("button", { name: "Show the first" }).click();
    await expect(
      panel(page).getByText("orders.total was dropped in the database."),
    ).toBeInViewport();
    await expect(page.getByRole("banner")).toBeInViewport({ ratio: 1 });
    await panel(page).getByRole("button", { name: "Remove this change" }).click();
    await expect(bar(page)).toContainText("1 pending change");
    await bar(page).getByRole("button", { name: "Apply", exact: true }).click();
    await expect(toast(page, "Applied 1 structure change")).toBeVisible();
    expect(await columnsOf(schema, "orders")).toContain("note text");
    await expect(changed).toHaveCount(0);
  });
});

// The larger table is past the size under which a rewrite is over in a moment.
const large = `
  CREATE TABLE SRC.orders (id integer PRIMARY KEY, qty integer, note text);
  CREATE TABLE SRC.regions (id integer PRIMARY KEY, name text);
  INSERT INTO SRC.orders SELECT i, i, repeat('x', 200) FROM generate_series(1, 60000) i;
  ANALYZE SRC.orders;`;

test("a staged change that blocks a large table is marked and listed under the statements, and asked about before Apply", async ({
  page,
}) => {
  await withSchemas(large, async (schema) => {
    const diagram = await designing(page, schema);
    const statements = bar(page).getByLabel("Statements of the pending diagram changes");
    const blocking = bar(page).getByRole("list", {
      name: "What the pending diagram changes block",
    });
    const asking = page.locator("wa-dialog[open]");

    // A new table and a new name are the catalog's alone: nothing is said of either.
    await page.getByRole("button", { name: "Add table" }).click();
    await expect(panel(page).getByLabel("Table name")).toBeFocused();
    await page.keyboard.type("sellers");
    await diagram.getByRole("button", { name: "Design regions" }).click();
    const renamed = page.waitForResponse(
      (r) =>
        r.url().includes("AssessSchemaChanges") &&
        !!r.request().postData()?.includes("renameTable"),
    );
    await panel(page).getByLabel("Table name").fill("areas");
    await panel(page).getByLabel("Name of new column").focus();
    expect((await renamed).ok()).toBe(true);
    await bar(page).getByRole("button", { name: "SQL", exact: true }).click();
    await expect(statements).toContainText("RENAME TO");
    await expect(bar(page).getByText(/block|not known/i)).toHaveCount(0);

    await diagram.getByRole("button", { name: "Design orders" }).click();
    await panel(page).getByLabel("Type of qty").fill("bigint");
    const chip = bar(page).getByRole("button", { name: "1 blocks a table" });
    await expect(chip).toHaveAttribute("aria-expanded", "true");
    await expect(statements).toContainText("CREATE TABLE");
    await expect(blocking.getByRole("listitem")).toHaveCount(1);
    await expect(blocking).toContainText("Blocks reads and writes while it rewrites the table");
    await expect(blocking).toContainText("about 60,000 rows");
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await expectAccessible(page, `what a design blocks, ${scheme}`);
    }
    await page.emulateMedia({ colorScheme: null });

    // Closed, or its drawer covers the question once the page is narrow.
    await panel(page).getByLabel("Table name").focus();
    await page.keyboard.press("Escape");
    await expect(panel(page)).toHaveCount(0);
    const apply = bar(page).getByRole("button", { name: "Apply", exact: true });
    await apply.click();
    await expect(asking.getByRole("list", { name: "What blocks a table" })).toContainText(
      /^orders: change column qty's type blocks reads and writes · \d+ MB$/,
    );
    const wide = page.viewportSize()!;
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(asking.getByText(/^orders: change column/)).toBeInViewport({ ratio: 1 });
    await page.setViewportSize(wide);
    await asking.getByRole("button", { name: "Cancel" }).click();
    await expect(asking).toHaveCount(0);
    expect(await columnsOf(schema, "orders")).toContain("qty integer");
    await apply.click();
    await asking.getByRole("button", { name: "Apply", exact: true }).click();
    await expect(toast(page, "Applied 3 structure changes")).toBeVisible();
    expect(await columnsOf(schema, "orders")).toContain("qty bigint");
    expect(await columnsOf(schema, "areas")).toHaveLength(2);
  });
});

test("a refused design changes nothing, and a read-only session saves its SQL but applies none", async ({
  page,
}) => {
  await withSchemas(shop + " INSERT INTO SRC.customers VALUES (1, 'x');", async (schema) => {
    const diagram = await designing(page, schema);
    await page.getByRole("button", { name: "Add table" }).click();
    await expect(panel(page).getByLabel("Table name")).toBeFocused();
    await page.keyboard.type("sellers");
    await diagram.getByRole("button", { name: "Design customers" }).click();
    await panel(page).getByLabel("Type of email").fill("integer");
    await bar(page).getByRole("button", { name: "Apply", exact: true }).click();
    await expect(bar(page).getByRole("alert")).toContainText("Nothing was changed");
    expect(await columnsOf(schema, "sellers")).toEqual([]);
    await expect(bar(page)).toContainText("2 pending changes");

    await designing(page, schema, { readOnly: true });
    await page.getByRole("button", { name: "Add table" }).click();
    await expect(bar(page)).toContainText("This session is read-only, so nothing is applied from it."); // prettier-ignore
    await expect(bar(page).getByRole("button", { name: "Apply", exact: true })).toBeDisabled();
    await expect(bar(page).getByRole("button", { name: "Save as SQL…" })).toBeEnabled();
  });
});

test("a picture shows what is staged with nothing left to the page's stylesheet, and the text only what the database has", async ({
  page,
  context,
}) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await withSchemas(shop, async (schema) => {
    const diagram = await designing(page, schema);
    await diagram.getByRole("button", { name: "Design lines" }).focus();
    await page.keyboard.press("Delete");
    await page.getByRole("button", { name: "Add table" }).click();
    await expect(panel(page).getByLabel("Table name")).toBeFocused();
    await page.keyboard.type("sellers");
    await expect(box(diagram, "sellers")).toBeVisible();

    const download = page.waitForEvent("download");
    await exportChart(page, "Download SVG", "Dark");
    const svg = (await downloaded(download)).bytes.toString("utf8");
    expect(svg).not.toMatch(/class=|var\(|oklch|context-stroke/);
    for (const text of ["sellers", "NEW", "DROPPED"]) {
      expect(svg).toContain(text);
    }

    await expect(page.getByRole("menuitem", { name: /Copy as Mermaid/ })).toBeHidden();
    await page.getByRole("button", { name: "Export", exact: true }).click();
    await page.getByRole("menuitem", { name: /Copy as Mermaid/ }).click();
    await expect(toast(page, "Copied the diagram as Mermaid")).toBeVisible();
    const mermaid = await page.evaluate(() => navigator.clipboard.readText());
    expect(mermaid).toContain("lines {");
    expect(mermaid).not.toContain("sellers");
  });
});

for (const colorScheme of ["light", "dark"] as const) {
  test(`the design, its form, and its bar have no accessibility violation in the ${colorScheme} scheme`, async ({
    page,
  }) => {
    await page.emulateMedia({ colorScheme });
    await withSchemas(shop, async (schema) => {
      const diagram = await designing(page, schema);
      await diagram.getByRole("button", { name: "Design lines" }).focus();
      await page.keyboard.press("Delete");
      await diagram.getByRole("button", { name: "Design orders" }).click();
      await panel(page).getByLabel("Type of total").fill("bigint");
      await panel(page).getByRole("button", { name: "Remove column customer_id" }).click();
      await panel(page).getByLabel("Name of new column").fill("seller_id");
      await bar(page).getByRole("button", { name: "SQL", exact: true }).click();
      await expect(panel(page).getByText("orders.seller_id needs a type.")).toBeVisible();
      await panel(page).getByLabel("Type of seller_id").fill("bigint");
      await expect(bar(page).getByLabel("Statements of the pending diagram changes")).toContainText("DROP TABLE"); // prettier-ignore
      await expectAccessible(page, "a design with its form open");
      await page.setViewportSize({ width: 390, height: 844 });
      await expect(page.locator("wa-drawer[open]").getByLabel("Table name")).toBeVisible();
      await expectAccessible(page, "a design's form on a phone");
    });
  });
}
