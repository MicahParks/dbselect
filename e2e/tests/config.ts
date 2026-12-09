import { existsSync, readFileSync, statSync, writeFileSync } from "node:fs";

import { type Page, test } from "@playwright/test";

import { managedServers } from "../playwright.config";

/** managed is the server whose config file the running test's project changes. */
export function managed() {
  const { name } = test.info().project;
  const server = managedServers[name];
  if (!server) {
    throw new Error(`the ${name} project has no server of its own`);
  }
  return server;
}

/** configFile is the managed server's config file as it stands on disk. */
export function configFile(): Record<string, unknown> & {
  connections?: Record<string, unknown>[];
} {
  return JSON.parse(readFileSync(managed().config, "utf8"));
}

/** keyringFile is what the managed server keeps in its keyring, by saved connection: empty before its first password. */
export function keyringFile(): Record<string, string> {
  const { keyring } = managed();
  return existsSync(keyring) ? JSON.parse(readFileSync(keyring, "utf8")) : {};
}

/** loseSecret takes a saved connection's password out of the keyring behind the app's back, as a hand in the system's own screen would. */
export function loseSecret(name: string) {
  const { [name]: _, ...kept } = keyringFile();
  writeFileSync(managed().keyring, JSON.stringify(kept));
}

/** configMode is the file's permission bits. */
export function configMode(): number {
  return statSync(managed().config).mode & 0o777;
}

/** currentSettings are the settings as the server holds them, to send back whole. */
export async function currentSettings(page: Page): Promise<Record<string, unknown>> {
  const response = await page.request.post("/dbselect.v1.ConfigService/GetSettings", { data: {} });
  return (await response.json()).settings;
}

/** putSettings replaces every setting the server holds, as a settings page's Save does. */
export async function putSettings(page: Page, settings: Record<string, unknown>) {
  const response = await page.request.post("/dbselect.v1.ConfigService/UpdateSettings", {
    data: { settings },
  });
  if (!response.ok()) {
    throw new Error(`the settings were not put back: ${await response.text()}`);
  }
}

/** forget deletes saved connections a rerun of a spec would otherwise find already there. */
export async function forget(page: Page, ...names: string[]) {
  for (const name of names) {
    await page.request.post("/dbselect.v1.ConfigService/DeleteSavedConnection", { data: { name } });
  }
}

/** more opens a saved connection's menu and picks an item from it. */
export async function more(page: Page, name: string, item: "Edit" | "Duplicate" | "Delete") {
  await page.getByRole("button", { name: `More for ${name}`, exact: true }).click();
  await page.getByRole("menuitem", { name: item }).click();
}
