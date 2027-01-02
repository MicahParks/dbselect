import { expect, test } from "@playwright/test";
import pg from "pg";

import { cockroachdbURL, savedCockroachDBName } from "../playwright.config";
import { connectSaved, openTable, structureBar, toast } from "./helpers";

const table = `kept_${process.pid}`;

/** run runs statements on the compose CockroachDB, and answers the last one's rows. */
async function run(...statements: string[]) {
  const client = new pg.Client({ connectionString: cockroachdbURL });
  await client.connect();
  try {
    let rows: Record<string, string>[] = [];
    for (const sql of statements) {
      rows = (await client.query<Record<string, string>>(sql)).rows;
    }
    return rows;
  } finally {
    await client.end();
  }
}

test("CockroachDB keeps the old check when it refuses the new one, and changes a primary key", async ({
  page,
}) => {
  await run(
    `CREATE TABLE e2e.${table} (id INT8 NOT NULL, qty INT8 NOT NULL, CONSTRAINT ${table}_pkey PRIMARY KEY (id), CONSTRAINT ${table}_qty CHECK (qty > 0))`,
    `INSERT INTO e2e.${table} VALUES (1, 1), (2, 2)`,
  );
  try {
    await connectSaved(page, savedCockroachDBName);
    await openTable(page, "e2e", table);
    await page.getByRole("tab", { name: "Structure" }).click();
    const bar = structureBar(page);
    const dialog = page.locator("wa-dialog[open]");
    const replace = async (name: string, kind: string, field: string, text: string) => {
      await page.getByRole("button", { name: `Drop constraint ${name}` }).click();
      await page.getByRole("button", { name: "Add key" }).click();
      await dialog.locator(".kind-tile-name").getByText(kind, { exact: true }).click();
      await dialog.getByRole("textbox", { name: field }).fill(text);
      await dialog.getByRole("textbox", { name: "Name" }).fill(name);
      await dialog.getByRole("button", { name: /^Add/ }).click();
      await bar.getByRole("button", { name: "Apply", exact: true }).click();
      await dialog.getByRole("button", { name: "Apply" }).click();
    };
    const kept = async () =>
      (
        await run(
          `SELECT pg_get_constraintdef(oid) AS is FROM pg_constraint WHERE conrelid = 'e2e.${table}'::regclass AND contype IN ('p', 'c') ORDER BY contype`,
        )
      ).map((row) => row["is"]);

    await replace(`${table}_qty`, "Check", "Condition", "qty > 1");
    await expect(bar.getByRole("alert")).toContainText("validation of CHECK", { timeout: 20_000 });
    await expect(bar.getByRole("alert")).not.toContainText("applied");
    expect(await kept()).toEqual(["CHECK ((qty > 0))", "PRIMARY KEY (id ASC)"]);
    await bar.getByRole("button", { name: "Discard" }).click();
    await dialog.getByRole("button", { name: "Discard" }).click();
    await expect(bar).not.toBeVisible();

    await replace(`${table}_pkey`, "Primary key", "Columns", "id, qty");
    await expect(toast(page, "Applied 2 structure changes")).toBeVisible({ timeout: 20_000 });
    expect(await kept()).toEqual(["CHECK ((qty > 0))", "PRIMARY KEY (id ASC, qty ASC)"]);
  } finally {
    await run(`DROP TABLE e2e.${table}`);
  }
});
