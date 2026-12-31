import { createCipheriv, randomBytes } from "node:crypto";
import { mkdirSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { expect, type Page, test } from "@playwright/test";

import { databaseURL, savedConnectionName, toolsHome } from "../playwright.config";
import { configFile, forget, keyringFile } from "./config";
import { expectAccessible, flip, openDialog, savedCard, toast } from "./helpers";

const target = new URL(databaseURL);
const imported = "tools-warehouse";
const secret = "invented-hunter2";
const names = [imported, "tools-orders", `${savedConnectionName} (DBeaver)`, "tools-grip"];

const postgres = (name: string, configuration: object, more: object = {}) => ({
  provider: "postgresql",
  driver: "postgres-jdbc",
  name,
  "save-password": true,
  configuration: { configurationType: "MANUAL", "auth-model": "native", ...configuration },
  ...more,
});

/** sources are a DBeaver project's connections, one of them to the test database. */
const sources = {
  folders: {},
  connections: {
    a: postgres(imported, {
      host: target.hostname,
      port: target.port,
      database: target.pathname.slice(1),
    }),
    b: postgres(savedConnectionName, {
      host: "db.example.com",
      port: "5432",
      database: "app",
      user: "reader",
      password: secret,
      properties: { prepareThreshold: "0" },
    }),
    c: {
      provider: "snowflake",
      driver: "snowflake_jdbc",
      name: "tools-lakehouse",
      configuration: { host: "acme.example.com" },
    },
  },
};

/** seal encrypts credentials as DBeaver does, with the key in its source. */
function seal(credentials: object): Buffer {
  const key = Buffer.from("babb4a9f774ab853c96c2d653dfe544a", "hex");
  const vector = randomBytes(16);
  const cipher = createCipheriv("aes-128-cbc", key, vector);
  return Buffer.concat([vector, cipher.update(JSON.stringify(credentials)), cipher.final()]);
}

const project = join(toolsHome, ".local/share/DBeaverData/workspace6/General/.dbeaver");

test.beforeEach(async ({ page }) => {
  rmSync(toolsHome, { recursive: true, force: true });
  mkdirSync(project, { recursive: true });
  writeFileSync(join(project, "data-sources.json"), JSON.stringify(sources));
  writeFileSync(
    join(project, "credentials-config.json"),
    seal({
      a: {
        "#connection": {
          user: target.username,
          password: decodeURIComponent(target.password),
        },
      },
    }),
  );
  await forget(page, ...names);
});

test.afterEach(async ({ page }) => {
  await forget(page, ...names);
  rmSync(toolsHome, { recursive: true, force: true });
});

const box = (page: Page, name: string) => page.getByRole("checkbox", { name: new RegExp(name) });

async function open(page: Page) {
  await page.goto("/connect");
  await page.getByRole("button", { name: "Import connections" }).click();
  await expect(page.getByRole("heading", { name: "Import connections" })).toBeVisible();
  await expect(box(page, imported)).toBeVisible();
}

test("another tool's connection is imported, asked for its password, and opened", async ({
  page,
}) => {
  await open(page);
  await expect(page.getByText("Passwords are not read.")).toBeVisible();
  await expect(box(page, "tools-lakehouse")).toBeDisabled();
  await expect(
    page.getByText("dbSelect does not connect to Snowflake, so this one stays behind."),
  ).toBeVisible();
  await expect(page.getByText("1 option left out")).toBeVisible();
  await expect(page.getByText("prepareThreshold")).toBeVisible();
  await expect(page.getByText(`saved as ${savedConnectionName} (DBeaver)`)).toBeVisible();
  await expect(page.getByText("not found in its usual place")).toHaveCount(3);

  // The test database is saved already, under another name, so its entry is ticked by hand.
  await expect(page.getByText(`already saved as ${savedConnectionName}`)).toBeVisible();
  await expect(box(page, imported)).not.toBeChecked();
  await flip(page, new RegExp(imported), "checkbox");

  await page.getByRole("button", { name: "Import", exact: true }).click();
  await expect(toast(page, "Imported")).toContainText("Each asks for its password");
  expect(JSON.stringify(configFile())).not.toContain(secret);

  // The entry that shares a name with a saved one is beside it, and neither lost anything.
  await expect(savedCard(page, `${savedConnectionName} (DBeaver)`)).toBeVisible();
  const card = savedCard(page, imported);
  await expect(card.getByText("needs password")).toBeVisible();
  await card.getByRole("button", { name: "Connect", exact: true }).click();

  const dialog = openDialog(page, `Password for ${imported}`);
  await dialog.getByLabel("Username").fill(target.username);
  await dialog.getByRole("textbox", { name: "Password" }).fill("not-the-password");
  await dialog.getByRole("button", { name: "Save and connect" }).click();
  await expect(dialog.getByText("It did not connect")).toBeVisible();
  await dialog.getByRole("textbox", { name: "Password" }).fill(decodeURIComponent(target.password));
  await dialog.getByRole("button", { name: "Save and connect" }).click();
  await page.waitForURL(/\/c\//);

  expect(keyringFile()[imported]).toBe(decodeURIComponent(target.password));
  await page.goto("/connect");
  await expect(savedCard(page, imported)).toBeVisible();
  await expect(savedCard(page, imported).getByText("needs password")).toHaveCount(0);
});

test("passwords come with the connections once asked for, and never to the page", async ({
  page,
}) => {
  await open(page);
  const bodies: string[] = [];
  page.on("response", async (response) => {
    if (response.url().includes("ToolConnections")) {
      bodies.push(await response.text());
    }
  });
  await flip(page, "Bring saved passwords");
  await expect(page.getByText("with its password", { exact: true })).toHaveCount(2);
  await flip(page, new RegExp(imported), "checkbox");
  await page.getByRole("button", { name: "Import", exact: true }).click();
  await expect(toast(page, "Imported")).toContainText("2 passwords saved in the system keyring");
  await expect.poll(() => bodies.length).toBeGreaterThan(0);
  expect(bodies.some((body) => body.includes(secret))).toBe(false);
  expect(keyringFile()[imported]).toBe(decodeURIComponent(target.password));

  const card = savedCard(page, imported);
  await expect(card.getByText("needs password")).toHaveCount(0);
  await card.getByRole("button", { name: "Connect", exact: true }).click();
  await page.waitForURL(/\/c\//);

  // The switch is off again, and what is saved now is left unticked.
  await open(page);
  await expect(page.getByRole("switch", { name: "Bring saved passwords" })).not.toBeChecked();
  await expect(box(page, imported)).not.toBeChecked();
  await expect(page.getByText("already saved", { exact: true })).toBeVisible();
});

test("a file of another tool is imported, and one of none is refused", async ({ page }) => {
  rmSync(toolsHome, { recursive: true, force: true });
  await page.goto("/connect/import");
  await expect(page.getByText("No connections found on this computer")).toBeVisible();
  const choose = (name: string, text: string) =>
    page
      .locator("wa-file-input input[type=file]")
      .setInputFiles({ name, mimeType: "text/plain", buffer: Buffer.from(text) });
  await choose("notes.txt", "hello");
  await expect(page.getByText("The file was not read")).toBeVisible();
  await choose(
    "dataSources.xml",
    `<project><component name="DataSourceManagerImpl"><data-source name="tools-grip" uuid="1"><jdbc-url>jdbc:mysql://my.example.com/shop</jdbc-url></data-source></component></project>`,
  );
  await expect(box(page, "tools-grip")).toBeChecked();
  await expect(page.getByText("The file was not read")).toHaveCount(0);
  await page.getByRole("button", { name: "Import", exact: true }).click();
  await expect(savedCard(page, "tools-grip")).toBeVisible();
});

for (const scheme of ["light", "dark"] as const) {
  test(`the import is accessible, ${scheme}, and fits a phone`, async ({ page }, info) => {
    await page.emulateMedia({ colorScheme: scheme });
    await open(page);
    await expectAccessible(page, `the import, ${scheme}`);
    await page.screenshot({ path: info.outputPath(`import-${scheme}.png`), fullPage: true });
    await page.setViewportSize({ width: 390, height: 800 });
    const wide = await page.evaluate(
      () => document.documentElement.scrollWidth > document.documentElement.clientWidth,
    );
    expect(wide).toBe(false);
    await page.screenshot({ path: info.outputPath(`import-${scheme}-phone.png`) });

    await page.setViewportSize({ width: 1280, height: 800 });
    await flip(page, new RegExp(imported), "checkbox");
    await page.getByRole("button", { name: "Import", exact: true }).click();
    await savedCard(page, imported).getByRole("button", { name: "Connect", exact: true }).click();
    const dialog = openDialog(page, `Password for ${imported}`);
    await expect(dialog.getByLabel("Username")).toBeFocused();
    await expectAccessible(page, `the password dialog, ${scheme}`);
    await page.screenshot({ path: info.outputPath(`dialog-${scheme}.png`) });
  });
}
