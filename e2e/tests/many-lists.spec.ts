import { expect, type Page, test } from "@playwright/test";

import { savedConnectionName } from "../playwright.config";
import { configFile, forget } from "./config";
import {
  connectSaved,
  downloaded,
  expectAccessible,
  flip,
  openDialog,
  postgres,
  searchPalette,
  toast,
} from "./helpers";

const other = "e2e_many_lists";

test.beforeAll(async () => {
  await postgres(`DROP DATABASE IF EXISTS ${other} WITH (FORCE)`, `CREATE DATABASE ${other}`);
});

test.afterAll(async () => {
  await postgres(`DROP DATABASE IF EXISTS ${other} WITH (FORCE)`);
});

const picker = (page: Page) => openDialog(page, "Run on");
const lists = () =>
  (configFile().databaseLists ?? []) as { id: string; name: string; databases: object[] }[];

async function openPicker(page: Page) {
  await searchPalette(page, "Run on many");
  await page.getByRole("option", { name: "Run on many databases…" }).click();
  await expect(picker(page).getByRole("searchbox")).toBeVisible();
}

async function check(page: Page, name: string) {
  await picker(page).getByRole("searchbox", { name: "Filter the databases" }).fill(name);
  await flip(page, name, "checkbox");
}

test("a list of databases is saved, run on, changed, exported, renamed, and deleted", async ({
  page,
}) => {
  await forget(page, "many-gone");
  for (const { id } of lists()) {
    await page.request.post("/dbselect.v1.DatabaseListService/DeleteDatabaseList", {
      data: { id },
    });
  }
  const created = await page.request.post("/dbselect.v1.DatabaseListService/CreateDatabaseList", {
    data: {
      databaseList: {
        name: "Leavers",
        databases: [{ connection: savedConnectionName }, { connection: "many-gone" }],
      },
    },
  });
  expect(created.ok()).toBe(true);

  await connectSaved(page, savedConnectionName);
  await page.getByRole("button", { name: "New query" }).first().click();
  // The palette offers the commands of the tab it was opened over.
  await expect(page.getByRole("link", { name: "Query 2" })).toHaveAttribute("aria-current", "page");
  await openPicker(page);
  await picker(page)
    .getByRole("tab", { name: /^Databases of / })
    .click();
  await check(page, other);
  await picker(page).getByRole("button", { name: "Save as a list…" }).click();
  await picker(page).getByRole("textbox", { name: "Name of the list" }).fill("Tenants");
  await expectAccessible(page, "a list being named");
  await page.keyboard.press("Enter");
  await expect(toast(page, "Saved Tenants")).toBeVisible();
  expect(lists().find((l) => l.name === "Tenants")?.databases).toEqual([
    { connection: savedConnectionName },
    { connection: savedConnectionName, database: other },
  ]);
  await expect(picker(page).getByText("changed", { exact: true })).toHaveCount(0);

  // A connection a list names and no longer saved stays in it, by name, until it is unchecked and the list saved.
  await picker(page).getByRole("combobox", { name: "List" }).click();
  await page.getByRole("option", { name: "Leavers · 2" }).click();
  await picker(page).getByRole("tab", { name: "Connections" }).click();
  await picker(page).getByRole("searchbox").fill("");
  await expect(picker(page).getByText("no longer saved")).toBeVisible();
  await picker(page).getByRole("button", { name: "Use 2 databases" }).click();
  await page.locator(".cm-content").click();
  await page.keyboard.insertText("SELECT 1 AS one");
  await page.keyboard.press("ControlOrMeta+Enter");
  const result = page.getByRole("toolbar", { name: "Result" });
  await expect(result).toContainText("1 of 2 databases");
  const gone = page
    .getByRole("listbox", { name: "Databases" })
    .getByRole("option", { name: "many-gone" });
  await expect(gone).toContainText("not run");
  await expect(gone).toContainText("It is no longer saved.");

  await openPicker(page);
  await flip(page, /^many-gone/, "checkbox");
  await expect(picker(page).getByText("changed", { exact: true })).toBeVisible();
  await picker(page).getByRole("button", { name: "Save", exact: true }).click();
  await expect(toast(page, "Saved Leavers")).toBeVisible();
  expect(lists().find((l) => l.name === "Leavers")?.databases).toHaveLength(1);
  await picker(page).getByRole("button", { name: "More for the list Leavers" }).click();
  await page.getByRole("menuitem", { name: "Rename…" }).click();
  await picker(page).getByRole("textbox", { name: "Name of the list" }).fill("Alone");
  await page.keyboard.press("Enter");
  await expect(toast(page, "Saved Alone")).toBeVisible();
  await picker(page).getByRole("button", { name: "More for the list Alone" }).click();
  await page.getByRole("menuitem", { name: "Delete the list…" }).click();
  const question = openDialog(page, "Delete the list Alone?");
  await expect(question).toContainText("The connections in it are not touched.");
  await question.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(toast(page, "Deleted Alone")).toBeVisible();
  expect(lists().map((l) => l.name)).toEqual(["Tenants"]);
  await expect(picker(page).getByRole("searchbox")).toBeVisible();
  await picker(page).getByRole("button", { name: "Cancel", exact: true }).click();

  await searchPalette(page, "Run on Tenants");
  await page.getByRole("option", { name: "Run on Tenants" }).click();
  await expect(page.getByRole("button", { name: "Runs on 2 databases" })).toBeVisible();

  await page.goto("/settings/transfer");
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Export" }).click();
  const { name, bytes } = await downloaded(download);
  await page.request.post("/dbselect.v1.DatabaseListService/DeleteDatabaseList", {
    data: { id: lists()[0]!.id },
  });
  expect(lists()).toEqual([]);
  await page.locator("wa-file-input input[type=file]").setInputFiles({
    name,
    mimeType: "application/json",
    buffer: bytes,
  });
  await expect(page.getByRole("checkbox", { name: /^Its 1 database list / })).toBeChecked();
  await page.getByRole("button", { name: "Import" }).click();
  await expect(toast(page, "its database lists")).toBeVisible();
  expect(lists().map((l) => l.name)).toEqual(["Tenants"]);
  await page.request.post("/dbselect.v1.DatabaseListService/DeleteDatabaseList", {
    data: { id: lists()[0]!.id },
  });
});
