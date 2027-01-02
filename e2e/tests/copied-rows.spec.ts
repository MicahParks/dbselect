import { expect, test } from "@playwright/test";

import { connect, openTable, postgres, toast } from "./helpers";

test("a row copied as an INSERT runs as it stands, without what the server fills, and the message names that", async ({
  page,
  context,
}) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await postgres(
    "DROP TABLE IF EXISTS e2e.copied_rows",
    `CREATE TABLE e2e.copied_rows (
      id int GENERATED ALWAYS AS IDENTITY PRIMARY KEY, body text, raw bytea, doc jsonb,
      size int GENERATED ALWAYS AS (length(body)) STORED)`,
    `INSERT INTO e2e.copied_rows (body, raw, doc) VALUES (E'it''s \\\\ two\\nlines', '\\x00ff', '{"n": 1.50}')`,
  );
  await connect(page);
  await openTable(page, "e2e", "copied_rows");
  await page.getByRole("gridcell", { name: /two/ }).click({ button: "right" });
  await page.getByRole("menuitem", { name: /^Copy row as INSERT/ }).click();
  await expect(
    toast(page, "Copied the row as an INSERT without id, size, which the server fills"),
  ).toBeVisible();
  const sql = await page.evaluate(() => navigator.clipboard.readText());
  expect(sql).toMatch(/^-- Left out, since the server fills it: "id", "size"\nINSERT INTO /);
  await postgres(sql);
  const rows = await postgres("SELECT body, raw::text, doc::text, size FROM e2e.copied_rows");
  expect(rows).toHaveLength(2);
  expect(rows[1]).toEqual(rows[0]);
});
