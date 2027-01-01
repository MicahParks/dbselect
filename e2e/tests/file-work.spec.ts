import { closeSync, mkdirSync, openSync, writeFileSync, writeSync } from "node:fs";
import { dirname } from "node:path";

import { expect, type Page, test } from "@playwright/test";

import { openFiles } from "./helpers";

const range = (page: Page) => page.locator(".pager-range");

function write(name: string, content: string): string {
  const path = test.info().outputPath("files", name);
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, content);
  return path;
}

test("a condition on a large file says how far it is, and is given up for the rows before it", async ({
  page,
}) => {
  const path = write("large.csv", "id,note\n");
  const file = openSync(path, "a");
  const block = "1234567,the same note on each of the rows\n".repeat(100_000);
  for (let i = 0; i < 60; i++) {
    writeSync(file, block);
  }
  closeSync(file);
  await page.goto("/connect");
  await openFiles(page, [path]);
  await expect(range(page)).toHaveText("1–25 of 6,000,000", { timeout: 20_000 });

  const box = page.getByRole("textbox", { name: /condition|WHERE/i });
  await box.fill("note LIKE '%zz%' AND id > 5");
  await box.press("Enter");
  const looking = page.getByRole("status").filter({ hasText: "Looking through the rows" });
  await expect(looking).toHaveText(/ [1-9]\d?%/);
  await looking.getByRole("button", { name: "Cancel" }).click();
  await expect(looking).toHaveCount(0);
  await expect(box).toHaveValue("");
  await expect(range(page)).toHaveText("1–25 of 6,000,000");
});

test("Problems names the line of the file each row begins on", async ({ page }) => {
  const path = write("lines.csv", 'id,note\n\n1,"two\nlines"\n2,a,b\n3\n');
  await page.goto("/connect");
  await openFiles(page, [path]);
  await expect(range(page)).toHaveText("1–3 of 3");
  await page.getByRole("tab", { name: /^Problems/ }).click();
  await expect(page.getByText("Row 2, line 5: ")).toBeVisible();
  await expect(page.getByText("Row 3, line 6: ")).toBeVisible();
});

test("a compare of two files is named by them, and stays over a reload", async ({ page }) => {
  const paths = ["march", "april"].map((name) => write(`${name}.csv`, "id,total\n1,2\n"));
  await page.goto("/connect");
  await openFiles(page, paths);
  await page.waitForURL(/\/t\/main\//);
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name: /^Compare…/ }).click();
  await expect(page).toHaveURL(/\/compare\?/);
  const tab = page.getByRole("link", { name: /march → april|april → march/ });
  await expect(tab).toBeVisible();
  const source = page.getByRole("combobox", { name: "Source file" }).first();
  const was = await source.inputValue();
  await page.getByText("Whole rows", { exact: true }).click();
  await expect(page.getByRole("button", { name: "Compare 1 pair of files" })).toBeEnabled();
  await page.reload();
  await expect(tab).toBeVisible();
  await expect(source).toHaveValue(was);
  await expect(page.getByRole("button", { name: "Compare 1 pair of files" })).toBeEnabled();
});
