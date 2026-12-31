import { expect, type Page, test } from "@playwright/test";

import {
  databaseURL,
  savedConnectionName,
  savedSQLiteName,
  sqliteFile,
} from "../playwright.config";
import { configFile, configMode, forget, keyringFile, loseSecret, more } from "./config";
import {
  chooseEngine,
  connectionSwitch,
  flip,
  moreOptions,
  pickColor,
  savedCard,
  toast,
  toastGone,
} from "./helpers";

/**
 * fillServer names a new connection and fills the form's fields for the server at target, its password the one
 * given, else target's.
 */
async function fillServer(page: Page, name: string, target: URL, password = target.password) {
  await page.getByRole("textbox", { name: "Name", exact: true }).fill(name);
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  await fields.getByRole("textbox", { name: "Host" }).fill(target.hostname);
  await fields.getByRole("spinbutton", { name: "Port" }).fill(target.port);
  await fields.getByRole("textbox", { name: "Database" }).fill(target.pathname.slice(1));
  await fields.getByRole("textbox", { name: "Username" }).fill(target.username);
  await fields.getByRole("textbox", { name: "Password" }).fill(password);
  return fields;
}

/** serverEntry is what the config file holds of a connection saved by fields for the server at target. */
function serverEntry(name: string, target: URL) {
  return {
    name,
    engine: "postgresql",
    host: target.hostname,
    port: Number(target.port),
    database: target.pathname.slice(1),
    username: target.username,
  };
}

test("a connection is saved, edited, duplicated, opened, and deleted from the screen", async ({
  page,
}) => {
  await forget(page, "made-here", "renamed", "renamed copy");
  await page.goto("/connect");
  await expect(savedCard(page, savedSQLiteName)).toBeVisible();

  await page.getByRole("button", { name: "New connection" }).click();
  await expect(page.getByRole("heading", { name: "New connection" })).toBeVisible();
  const save = page.getByRole("button", { name: "Save", exact: true });
  await expect(save).toBeDisabled();
  await expect(page.getByRole("button", { name: "Save & connect" })).toBeDisabled();
  await chooseEngine(page, "SQLite");
  await page.getByRole("textbox", { name: "Database file" }).fill(sqliteFile);
  await page.getByRole("textbox", { name: "Name", exact: true }).fill("made-here");
  await save.click();

  await expect(page.getByRole("heading", { name: "Connect to a database" })).toBeVisible();
  await expect(toast(page, "Saved made-here")).toBeVisible();
  await expect(savedCard(page, "made-here")).toContainText(sqliteFile);
  expect(configFile().connections).toContainEqual({
    name: "made-here",
    engine: "sqlite",
    file: sqliteFile,
  });
  expect(configMode()).toBe(0o600);

  await more(page, "made-here", "Edit");
  await expect(page.getByRole("heading", { name: "Edit connection" })).toBeVisible();
  const name = page.getByRole("textbox", { name: "Name", exact: true });
  await expect(name).toHaveValue("made-here");
  await expect(page.getByRole("textbox", { name: "Database file" })).toHaveValue(sqliteFile);
  await name.fill("renamed");
  await moreOptions(page);
  await flip(page, "Read-only");
  await save.click();
  await expect(savedCard(page, "renamed")).toContainText("read-only");
  await expect(savedCard(page, "made-here")).toHaveCount(0);

  await more(page, "renamed", "Duplicate");
  await expect(name).toHaveValue("renamed copy");
  await page.getByRole("button", { name: "Save & connect" }).click();
  await page.waitForURL(/\/c\/[0-9a-f]+/);
  await expect(page.locator("header").getByText("read-only", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: /^renamed copy/ })).toBeVisible();

  await page.goto("/connect");
  await more(page, "renamed copy", "Delete");
  const dialog = page.locator("wa-dialog[open]");
  await expect(dialog.getByText("renamed copy")).toBeVisible();
  await dialog.getByRole("button", { name: "Delete" }).click();
  await expect(toast(page, "Deleted renamed copy")).toBeVisible();
  await expect(savedCard(page, "renamed copy")).toHaveCount(0);
  await expect(savedCard(page, "renamed")).toBeVisible();
  expect(configFile().connections?.map((c) => c.name)).not.toContain("renamed copy");
});

test("a connection's color and Confirm writes are saved from the form, mark its card and its window, and come off again", async ({
  page,
}) => {
  await forget(page, "guarded");
  await page.goto("/connect/new");
  await chooseEngine(page, "SQLite");
  await page.getByRole("textbox", { name: "Database file" }).fill(sqliteFile);
  await page.getByRole("textbox", { name: "Name", exact: true }).fill("guarded");
  await moreOptions(page);
  await flip(page, "Confirm writes");
  await pickColor(page, "Red");
  const save = page.getByRole("button", { name: "Save", exact: true });
  await save.click();

  const card = savedCard(page, "guarded");
  await expect(card).toContainText("confirm writes");
  await expect(card).toHaveAttribute("data-mark-ink", "light");
  const entry = { name: "guarded", engine: "sqlite", file: sqliteFile };
  expect(configFile().connections).toContainEqual({
    ...entry,
    color: "#dc2626",
    confirmWrites: true,
  });

  // The window of a colored connection has the color along its top bar, and says that it confirms writes.
  await card.getByRole("button", { name: "Connect", exact: true }).click();
  await page.waitForURL(/\/c\/[0-9a-f]+/);
  const bar = page.locator("header.topbar");
  await expect(bar).toHaveCSS("border-top-color", "rgb(220, 38, 38)");
  await expect(bar.getByText("confirm writes", { exact: true })).toBeVisible();
  await connectionSwitch(page).click();
  await expect(
    page.getByRole("menuitemcheckbox", { name: /^guarded/ }).locator(".mark-swatch"),
  ).toHaveCSS("background-color", "rgb(220, 38, 38)");
  await page.keyboard.press("Escape");

  // The fold opens by itself on what is set, and both come off.
  await page.goto("/connect");
  await more(page, "guarded", "Edit");
  await expect(page.getByRole("switch", { name: "Confirm writes" })).toBeChecked();
  const color = page.getByRole("group", { name: "Color" });
  await expect(color.getByText("Red", { exact: true })).toBeVisible();
  await flip(page, "Confirm writes");
  await color.getByRole("button", { name: "No color" }).click();
  await expect(color.getByText("None", { exact: true })).toBeVisible();
  await save.click();
  await expect(card).toBeVisible();
  await expect(card).not.toContainText("confirm writes");
  await expect(card).not.toHaveAttribute("data-mark-ink");
  expect(configFile().connections).toContainEqual(entry);
  await forget(page, "guarded");
});

test("a saved URL comes back whole to be edited, and a saved password is kept in the keyring until the form moves it to the file", async ({
  page,
}) => {
  await forget(page, "with-password");
  await page.goto("/connect");
  await expect(savedCard(page, savedConnectionName)).toContainText("connection URL");
  await more(page, savedConnectionName, "Edit");
  await expect(page.getByRole("tab", { name: "URL" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("textbox", { name: "Connection URL" })).toHaveValue(databaseURL);

  const target = new URL(databaseURL);
  await page.goto("/connect/new");
  const fields = await fillServer(page, "with-password", target);
  // A new connection's password goes to the keyring, which the saved connection then opens with.
  await moreOptions(page);
  const store = page.getByRole("combobox", { name: "Store password in" });
  await expect(store).toHaveValue("System keyring");
  await page.getByRole("button", { name: "Save & connect" }).click();
  await page.waitForURL(/\/c\/[0-9a-f]+/);
  await expect(page.getByRole("button", { name: /^with-password/ })).toBeVisible();
  const entry = serverEntry("with-password", target);
  expect(configFile().connections).toContainEqual({ ...entry, passwordStore: "keyring" });
  expect(keyringFile()).toMatchObject({ "with-password": target.password });

  await page.goto("/connect");
  await expect(savedCard(page, "with-password")).toContainText(`${target.username}@${target.host}`);
  await expect(savedCard(page, "with-password")).not.toContainText(`:${target.password}@`);
  await more(page, "with-password", "Edit");
  await expect(fields.getByRole("textbox", { name: "Password" })).toHaveValue(target.password);
  await moreOptions(page);
  await expect(store).toHaveValue("System keyring");

  await store.click();
  await page.getByRole("option", { name: "Config file" }).click();
  await expect(page.getByText("its password in plain text")).toBeVisible();
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(toast(page, "Saved with-password")).toBeVisible();
  expect(configFile().connections).toContainEqual({ ...entry, password: target.password });
  expect(keyringFile()).not.toHaveProperty("with-password");
});

test("a password a command prints opens the saved connection, and the form shows the command with a link to the docs", async ({
  page,
}) => {
  await forget(page, "by-command");
  const target = new URL(databaseURL);
  await page.goto("/connect/new");
  await moreOptions(page);
  // The form links to the docs' section on these commands whatever the store.
  await expect(page.getByRole("link", { name: "how to write one" })).toHaveAttribute(
    "href",
    "/docs/passwords#a-password-from-a-command",
  );
  const fields = await fillServer(page, "by-command", target, "typed before the store moved");

  const store = page.getByRole("combobox", { name: "Store password in" });
  await store.click();
  await page.getByRole("option", { name: "A command" }).click();
  await expect(fields.getByRole("textbox", { name: "Password" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Connect once" })).toBeDisabled();
  await expect(page.getByText("Connect once runs no command")).toBeVisible();
  // The command prints the password on its first line, and a line the app must not take for it.
  const command = page.getByRole("textbox", { name: "Command" });
  await command.fill(`printf '%s\\n' ${target.password} 'a second line'`);
  await page.getByRole("button", { name: "Save & connect" }).click();
  await page.waitForURL(/\/c\/[0-9a-f]+/);
  await expect(page.getByRole("button", { name: /^by-command/ })).toBeVisible();
  const entry = serverEntry("by-command", target);
  expect(configFile().connections).toContainEqual({
    ...entry,
    passwordCommand: ["printf", "%s\\n", target.password, "a second line"],
  });
  expect(keyringFile()).not.toHaveProperty("by-command");

  // The edit form shows the command as one line, never what it printed, and says what a failing one wrote:
  // More options is open on a connection whose password a command prints.
  await page.goto("/connect");
  await more(page, "by-command", "Edit");
  await expect(page.locator("wa-details.form-more")).toHaveAttribute("open");
  await expect(store).toHaveValue("A command");
  await expect(command).toHaveValue(`printf %s\\n ${target.password} "a second line"`);
  await command.fill("sh -c 'echo the vault is locked >&2; exit 1'");
  await page.getByRole("button", { name: "Save & connect" }).click();
  await expect(page.getByText("Saved, but the connection failed")).toBeVisible();
  await expect(
    page.getByText(
      'the password of "by-command" was not read from its command: the vault is locked',
    ),
  ).toBeVisible();

  const opened = page.waitForEvent("popup");
  await page.getByRole("link", { name: "The command for 1Password, Bitwarden, and pass" }).click();
  const docs = await opened;
  await expect(docs).toHaveURL(/\/docs\/passwords#a-password-from-a-command$/);
  await expect(docs.getByRole("heading", { name: "A password from a command" })).toBeInViewport();
  await expect(docs.getByRole("heading", { name: /^1Password/ })).toBeVisible();
});

test("an SSH tunnel through jump hosts signs in with a key file, its passphrase kept in the keyring, and goes back to the agent", async ({
  page,
}) => {
  await forget(page, "through-jumps");
  const target = new URL(databaseURL);
  await page.goto("/connect/new");
  await fillServer(page, "through-jumps", target);

  await moreOptions(page);
  await page.getByText("SSH tunnel", { exact: true }).click();
  await page.getByRole("textbox", { name: "SSH host" }).fill("db-bastion.invalid");
  const jump = page.getByRole("textbox", { name: "Jump hosts" });
  await jump.fill(" ops@edge.invalid:2222 , bastion2.invalid,");
  await page.getByRole("radio", { name: "Key file" }).click();
  await expect(page.getByText("The key file alone signs in at every host")).toBeVisible();
  const keyFile = page.getByRole("textbox", { name: "Key file" });
  await keyFile.fill("~/.ssh/prod_ed25519");
  const passphrase = page.getByRole("textbox", { name: "Passphrase", exact: true });
  await passphrase.fill("correct horse");
  const store = page.getByRole("combobox", { name: "Its passphrase in" });
  await expect(store).toHaveValue("System keyring");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(toast(page, "Saved through-jumps")).toBeVisible();
  await expect(savedCard(page, "through-jumps")).toContainText("ssh db-bastion.invalid");

  const entry = { ...serverEntry("through-jumps", target), passwordStore: "keyring" };
  expect(configFile().connections).toContainEqual({
    ...entry,
    ssh: {
      host: "db-bastion.invalid",
      jump: ["ops@edge.invalid:2222", "bastion2.invalid"],
      keyFile: { path: "~/.ssh/prod_ed25519", passphraseStore: "keyring" },
    },
  });
  expect(keyringFile()).toMatchObject({ "\u0000ssh\u0000through-jumps": "correct horse" });

  await more(page, "through-jumps", "Edit");
  await expect(jump).toHaveValue("ops@edge.invalid:2222, bastion2.invalid");
  await expect(page.getByRole("radio", { name: "Key file" })).toBeChecked();
  await expect(keyFile).toHaveValue("~/.ssh/prod_ed25519");
  await expect(passphrase).toHaveValue("correct horse");

  // A passphrase a command prints is a saved connection's: Connect once runs none.
  const connectOnce = page.getByRole("button", { name: "Connect once" });
  await expect(connectOnce).toBeEnabled();
  await store.click();
  await page.getByRole("option", { name: "A command" }).click();
  await expect(passphrase).toHaveCount(0);
  await expect(connectOnce).toBeDisabled();
  await expect(page.getByText("Its SSH key's passphrase comes from a command")).toBeVisible();

  await page.getByRole("radio", { name: "SSH agent" }).click();
  await expect(keyFile).toHaveCount(0);
  await expect(connectOnce).toBeEnabled();
  await toastGone(page, "Saved through-jumps");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(toast(page, "Saved through-jumps")).toBeVisible();
  expect(configFile().connections).toContainEqual({
    ...entry,
    ssh: { host: "db-bastion.invalid", jump: ["ops@edge.invalid:2222", "bastion2.invalid"] },
  });
  expect(keyringFile()).not.toHaveProperty("\u0000ssh\u0000through-jumps");
});

test("a SQLite file on a server is saved with the SSH server that holds it, and never looked for here", async ({
  page,
}) => {
  await forget(page, "on-a-server");
  await page.goto("/connect/new");
  await page.getByRole("textbox", { name: "Name", exact: true }).fill("on-a-server");
  await chooseEngine(page, "SQLite");
  const place = page.getByRole("combobox", { name: "The file is" });
  await expect(place).toHaveValue("On this machine");
  await page.getByRole("textbox", { name: "Database file" }).fill(sqliteFile);
  const save = page.getByRole("button", { name: "Save", exact: true });
  await expect(save).toBeEnabled();

  await place.click();
  await page.getByRole("option", { name: "On a server, over SSH" }).click();
  await expect(page.getByRole("textbox", { name: "Database file" })).toHaveCount(0);
  await expect(page.getByText("If an app is writing to this file")).toBeVisible();
  for (const name of ["Save", "Save & connect", "Connect once"]) {
    await expect(page.getByRole("button", { name, exact: true })).toBeDisabled();
  }
  await expect(page.getByText("Give the SSH server that holds the file.")).toBeVisible();

  await page.getByRole("textbox", { name: "SSH host" }).fill("app-server.invalid");
  await page.getByRole("textbox", { name: "SSH user" }).fill("www-data");
  const file = page.getByRole("textbox", { name: "File on the server" });
  await expect(page.getByText("A path on app-server.invalid")).toBeVisible();
  await file.fill("/var/lib/app/app.db");
  await moreOptions(page);
  await expect(page.getByText("SSH tunnel", { exact: true })).toHaveCount(0);
  await save.click();
  await expect(toast(page, "Saved on-a-server")).toBeVisible();
  const card = savedCard(page, "on-a-server");
  await expect(card).toContainText("ssh app-server.invalid");
  await expect(card).toContainText("/var/lib/app/app.db");
  expect(configFile().connections).toContainEqual({
    name: "on-a-server",
    engine: "sqlite",
    file: "/var/lib/app/app.db",
    ssh: { host: "app-server.invalid", user: "www-data" },
  });

  await card.getByRole("button", { name: "Connect", exact: true }).click();
  await expect(card.getByText("Connection failed")).toBeVisible();
  await expect(card).toContainText("app-server.invalid");

  await more(page, "on-a-server", "Edit");
  await page.getByRole("button", { name: "Connect once" }).click();
  await expect(page.getByRole("alert").getByText("Connection failed")).toBeInViewport();
  await expect(place).toHaveValue("On a server, over SSH");
  await expect(file).toHaveValue("/var/lib/app/app.db");
  await place.click();
  await page.getByRole("option", { name: "On this machine" }).click();
  await page.getByRole("textbox", { name: "Database file" }).fill(sqliteFile);
  await toastGone(page, "Saved on-a-server");
  await save.click();
  await expect(toast(page, "Saved on-a-server")).toBeVisible();
  expect(configFile().connections).toContainEqual({
    name: "on-a-server",
    engine: "sqlite",
    file: sqliteFile,
  });
});

test("an SSH tunnel signs in with a password kept in the keyring, and a command for it is a saved connection's", async ({
  page,
}) => {
  await forget(page, "by-ssh-password");
  const target = new URL(databaseURL);
  await page.goto("/connect/new");
  await fillServer(page, "by-ssh-password", target);

  await moreOptions(page);
  await page.getByText("SSH tunnel", { exact: true }).click();
  await page.getByRole("textbox", { name: "SSH host" }).fill("db-bastion.invalid");
  await page.getByRole("radio", { name: "Password", exact: true }).click();
  await expect(page.getByText("The password alone signs in at every host")).toBeVisible();
  const password = page.getByRole("textbox", { name: "SSH password", exact: true });
  await password.fill("tunnel secret");
  const store = page.getByRole("combobox", { name: "SSH password in" });
  await expect(store).toHaveValue("System keyring");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(toast(page, "Saved by-ssh-password")).toBeVisible();

  const entry = { ...serverEntry("by-ssh-password", target), passwordStore: "keyring" };
  expect(configFile().connections).toContainEqual({
    ...entry,
    ssh: { host: "db-bastion.invalid", password: { passwordStore: "keyring" } },
  });
  expect(keyringFile()).toMatchObject({
    "\u0000ssh-password\u0000by-ssh-password": "tunnel secret",
  });

  await more(page, "by-ssh-password", "Edit");
  await expect(page.getByRole("radio", { name: "Password", exact: true })).toBeChecked();
  await expect(password).toHaveValue("tunnel secret");

  const connectOnce = page.getByRole("button", { name: "Connect once" });
  await expect(connectOnce).toBeEnabled();
  await store.click();
  await page.getByRole("option", { name: "A command" }).click();
  await expect(password).toHaveCount(0);
  await expect(connectOnce).toBeDisabled();
  await expect(page.getByText("Its SSH password comes from a command")).toBeVisible();
  await page
    .getByRole("textbox", { name: "SSH password command" })
    .fill("op read op://Prod/bastion/password");
  await toastGone(page, "Saved by-ssh-password");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(toast(page, "Saved by-ssh-password")).toBeVisible();
  expect(configFile().connections).toContainEqual({
    ...entry,
    ssh: {
      host: "db-bastion.invalid",
      password: { passwordCommand: ["op", "read", "op://Prod/bastion/password"] },
    },
  });
  expect(keyringFile()).not.toHaveProperty("\u0000ssh-password\u0000by-ssh-password");
});

test("a password the keyring lost is said where it is asked for, and the form takes it again", async ({
  page,
}) => {
  await forget(page, "lost");
  const target = new URL(databaseURL);
  const withoutPassword = databaseURL.replace(`:${target.password}@`, "@");
  await page.request.post("/dbselect.v1.ConfigService/CreateSavedConnection", {
    data: {
      connection: { name: "lost", url: databaseURL, passwordStore: "PASSWORD_STORE_KEYRING" },
    },
  });
  expect(configFile().connections).toContainEqual({
    name: "lost",
    url: withoutPassword,
    passwordStore: "keyring",
  });
  expect(keyringFile()).toMatchObject({ lost: databaseURL });
  loseSecret("lost");

  await page.goto("/connect");
  await savedCard(page, "lost").getByRole("button", { name: "Connect", exact: true }).click();
  await expect(
    page.getByText(
      'the system keyring has no password for "lost": edit the connection and enter it again',
    ),
  ).toBeVisible();

  await more(page, "lost", "Edit");
  await expect(page.getByText("The password was not read from the system keyring")).toBeVisible();
  const url = page.getByRole("textbox", { name: "Connection URL" });
  await expect(url).toHaveValue(withoutPassword);
  await moreOptions(page);
  await expect(page.getByRole("combobox", { name: "Store password in" })).toHaveValue(
    "System keyring",
  );
  await url.fill(databaseURL);
  await page.getByRole("button", { name: "Save & connect" }).click();
  await page.waitForURL(/\/c\/[0-9a-f]+/);
  expect(keyringFile()).toMatchObject({ lost: databaseURL });
});

test("what the config refuses is said on the form, and a connection that fails to open is still saved", async ({
  page,
}) => {
  await forget(page, "nobody", "unreachable");
  await page.goto("/connect/new");
  await page.getByRole("textbox", { name: "Name", exact: true }).fill("nobody");
  await page.getByRole("textbox", { name: "Database" }).fill("app");
  const save = page.getByRole("button", { name: "Save", exact: true });
  await save.click();
  await expect(page.getByText("The connection was not saved")).toBeVisible();
  await expect(page.getByText('connection "nobody": username is required')).toBeVisible();

  await page.getByRole("textbox", { name: "Name", exact: true }).fill(savedSQLiteName);
  await page.getByRole("textbox", { name: "Username" }).fill("someone");
  await save.click();
  await expect(
    page.getByText(`a saved connection is already named "${savedSQLiteName}"`),
  ).toBeVisible();

  await page.getByRole("textbox", { name: "Name", exact: true }).fill("unreachable");
  await page.getByRole("tab", { name: "URL" }).click();
  await page
    .getByLabel("Connection URL")
    .fill("postgres://nobody:wrong@127.0.0.1:1/nothing?connect_timeout=1");
  await page.getByRole("button", { name: "Save & connect" }).click();
  await expect(page.getByText("Saved, but the connection failed")).toBeVisible();
  await expect(page.getByRole("heading", { name: "Edit connection" })).toBeVisible();
  expect(configFile().connections?.map((c) => c.name)).toContain("unreachable");

  await save.click();
  await expect(savedCard(page, "unreachable")).toBeVisible();
});
