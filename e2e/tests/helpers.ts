import { randomBytes } from "node:crypto";
import { readFileSync } from "node:fs";
import { connect as dial } from "node:net";

import AxeBuilder from "@axe-core/playwright";
import { expect, type Download, type Locator, type Page } from "@playwright/test";
import pg from "pg";

import { cockroachdbURL, databaseURL } from "../playwright.config";

import {
  appMenu,
  connectionMenu,
  connectionSwitch,
  connectOnce,
  flip,
  moreOptions,
  openDialog,
  pickColor,
  settled,
  toast,
} from "./screens";

export * from "./round-trips";
export * from "./screens";

/**
 * connect opens the database by its URL from the connection form, saving nothing, and lands in the workspace:
 * read-only, asking before a write, or in one of the colors the form suggests, where the options say so.
 */
export async function connect(
  page: Page,
  options?: { readOnly?: boolean; confirmWrites?: boolean; color?: string },
) {
  await page.goto("/connect/new");
  await page.getByRole("tab", { name: "URL" }).click();
  await page.getByLabel("Connection URL").fill(databaseURL);
  if (options) {
    await moreOptions(page);
    if (options.readOnly) await flip(page, "Read-only");
    if (options.confirmWrites) await flip(page, "Confirm writes");
    if (options.color !== undefined) await pickColor(page, options.color);
  }
  await connectOnce(page);
}

/** postgres runs statements on the compose PostgreSQL, each in turn, and answers the last one's rows. */
export function postgres(...statements: string[]): Promise<Record<string, unknown>[]> {
  return postgresIn(new URL(databaseURL).pathname.slice(1), ...statements);
}

/** postgresIn runs statements as postgres does, on another database of the same server. */
export async function postgresIn(
  database: string,
  ...statements: string[]
): Promise<Record<string, unknown>[]> {
  const url = new URL(databaseURL);
  url.pathname = `/${database}`;
  const client = new pg.Client({ connectionString: url.href });
  await client.connect();
  try {
    let rows: Record<string, unknown>[] = [];
    for (const statement of statements) {
      // A string of several statements answers a result each.
      const results = (await client.query(statement)) as pg.QueryResult | pg.QueryResult[];
      rows = [results].flat().at(-1)!.rows;
    }
    return rows;
  } finally {
    await client.end();
  }
}

/**
 * withSchemas makes two schemas of a test's own in the compose PostgreSQL, SRC and TGT in the statements given,
 * runs the test's body on their names, and drops them however it ends: the server is every session's.
 */
export async function withSchemas(
  statements: string,
  body: (source: string, target: string) => Promise<void>,
) {
  const tag = randomBytes(4).toString("hex");
  const source = `cmp_src_${tag}`;
  const target = `cmp_tgt_${tag}`;
  await postgres(
    `CREATE SCHEMA ${source}; CREATE SCHEMA ${target}; ` +
      statements.replaceAll("SRC", source).replaceAll("TGT", target),
  );
  try {
    await body(source, target);
  } finally {
    await postgres(
      `DROP SCHEMA IF EXISTS ${source} CASCADE; DROP SCHEMA IF EXISTS ${target} CASCADE`,
    );
  }
}

/** pick picks an option of a select, as one of a compare's four fields. */
export async function pick(page: Page, field: string, option: string | RegExp) {
  await page.getByRole("combobox", { name: field }).click();
  await page.getByRole("option", { name: option, exact: typeof option === "string" }).click();
}

/** endable is a session a test may end from the activity view: it loses its connection, which is no failure. */
async function endable(connectionString: string) {
  const client = new pg.Client({ connectionString });
  client.on("error", () => {});
  await client.connect();
  return client;
}

/**
 * cockroachLocks holds a row of the compose CockroachDB in one session's open transaction, and has two others'
 * updates wait for it. It answers their session ids, and release, which ends all three and drops the table.
 */
export async function cockroachLocks() {
  const table = `e2e.locks_${randomBytes(4).toString("hex")}`;
  const update = `UPDATE ${table} SET n = n + 1 WHERE id = 1`;
  const clients = await Promise.all([1, 2, 3].map(() => endable(cockroachdbURL)));
  const [holder, ...waiters] = clients;
  await holder!.query(`CREATE TABLE ${table} (id INT8 PRIMARY KEY, n INT8 NOT NULL)`);
  await holder!.query(`INSERT INTO ${table} VALUES (1, 0)`);
  const ids: string[] = [];
  for (const client of clients) {
    ids.push((await client.query<{ session_id: string }>("SHOW session_id")).rows[0]!.session_id);
  }
  await holder!.query("BEGIN");
  await holder!.query(update);
  const waits = waiters.map((w) => w.query(update).catch(() => {}));
  return {
    holder: ids[0]!,
    waiters: ids.slice(1),
    release: async () => {
      await holder!.query("ROLLBACK").catch(() => {});
      await Promise.all(waits);
      await waiters[0]!.query(`DROP TABLE ${table}`);
      await Promise.all(clients.map((c) => c.end().catch(() => {})));
    },
  };
}

/**
 * lockChain makes a lock chain on the compose PostgreSQL, on a table in a schema of its own: one session updates
 * a row in a transaction it leaves open, a second's update of the row waits for it, and a third's ALTER TABLE
 * waits behind both. It answers each one's backend pid, and release, which ends all three and drops the schema.
 */
export async function lockChain() {
  const schema = `e2e_locks_${randomBytes(4).toString("hex")}`;
  const table = `${schema}.held`;
  await postgres(
    `CREATE SCHEMA ${schema}`,
    `CREATE TABLE ${table} (id integer PRIMARY KEY, n integer NOT NULL)`,
    `INSERT INTO ${table} VALUES (1, 0)`,
  );
  const session = async () => {
    const client = await endable(databaseURL);
    const backend = await client.query<{ pid: number }>("SELECT pg_backend_pid() AS pid");
    return { client, pid: backend.rows[0]!.pid };
  };
  const [holder, waiter, changer] = [await session(), await session(), await session()];
  await holder.client.query(`BEGIN; UPDATE ${table} SET n = n + 1 WHERE id = 1`);
  const waits = [waiter.client.query(`UPDATE ${table} SET n = n + 1 WHERE id = 1`).catch(() => {})];
  // The schema change is behind both once the update waits: asked for first, it would hold the update back.
  await expect
    .poll(async () => (await postgres(`SELECT pg_blocking_pids(${waiter.pid}) AS pids`))[0]?.pids)
    .toEqual([holder.pid]);
  waits.push(changer.client.query(`ALTER TABLE ${table} ADD COLUMN extra integer`).catch(() => {}));
  return {
    holder: holder.pid,
    waiter: waiter.pid,
    changer: changer.pid,
    release: async () => {
      await holder.client.query("ROLLBACK").catch(() => {});
      await Promise.all(waits);
      await Promise.all([holder, waiter, changer].map((s) => s.client.end().catch(() => {})));
      await postgres(`DROP SCHEMA IF EXISTS ${schema} CASCADE`);
    },
  };
}

/**
 * inConnectionMenu counts the items of this name in the workspace's connection menu, which it opens and closes:
 * one where the connection offers it, none where its engine does not.
 */
export async function inConnectionMenu(page: Page, item: string | RegExp): Promise<number> {
  await connectionSwitch(page).click();
  await expect(page.getByRole("menuitem", { name: "Disconnect" })).toBeVisible();
  const count = await page.getByRole("menuitem", { name: item }).count();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menuitem", { name: "Disconnect" })).toBeHidden();
  return count;
}

/**
 * openDependency opens a thing in a list of what uses what, and waits until what is under it stands still: it slides
 * out of a box that hides the rest, which a press on something still hidden scrolls, so the press lands beside it.
 */
export async function openDependency(item: Locator) {
  await item.locator(".dep-name").first().click();
  await expect(item.locator('[part~="children"]').first()).toHaveAttribute("style", /height: auto/);
}

/** statusLine is the line across the workspace's foot: the server and its version, who is signed in to what. */
export function statusLine(page: Page) {
  return page.locator("footer.statusbar");
}

/** typeSql replaces what the SQL editor in within holds: an open drawer's, or the page's one. */
export async function typeSql(page: Page, within: Page | Locator, sql: string) {
  await within.locator(".cm-content").click();
  await page.keyboard.press("ControlOrMeta+a");
  await page.keyboard.press("Delete");
  await page.keyboard.insertText(sql);
}

/** typeOut replaces what an editor holds with text typed a key at a time, as a hand does: completion opens on it. */
export async function typeOut(page: Page, editor: Locator, text: string) {
  await editor.click();
  await page.keyboard.press("ControlOrMeta+a");
  await page.keyboard.press("Delete");
  await page.keyboard.type(text);
}

const FAILING_IMPACTS = ["serious", "critical"];

/** where names the element axe faults, with the colors it measured when it faults their contrast. */
function where(node: { target: unknown[]; any: { data?: unknown }[] }): string {
  const colors = node.any[0]?.data as
    { fgColor?: string; bgColor?: string; contrastRatio?: number } | undefined;
  const measured =
    colors?.contrastRatio === undefined
      ? ""
      : ` (${colors.fgColor} on ${colors.bgColor}, ${colors.contrastRatio}:1)`;
  return node.target.join(" ") + measured;
}

/**
 * expectAccessible fails on any serious or critical axe violation on the page as it stands, or in the part of it
 * within selects.
 */
export async function expectAccessible(page: Page, what: string, within?: string) {
  await settled(page);
  // A dialog fades in, and axe measures its text at the contrast it has then. The fade runs in the dialog's
  // shadow root, where document.getAnimations() does not look.
  await page.waitForFunction(() =>
    [...document.querySelectorAll("wa-dialog[open]")].every(
      (dialog) =>
        getComputedStyle(dialog.shadowRoot?.querySelector("dialog") ?? dialog).opacity === "1",
    ),
  );
  const axe = new AxeBuilder({ page });
  if (within !== undefined) axe.include(within);
  const { violations } = await axe.analyze();
  const failing = violations
    .filter((v) => FAILING_IMPACTS.includes(v.impact ?? ""))
    .map((v) => `${v.id}: ${v.help} at ${v.nodes.map(where).join(", ")}`);
  expect(failing, `${what} has serious or critical accessibility violations`).toEqual([]);
}

/**
 * toastGone waits for a toast to close, before an action whose toast has the same words: a toast lasts 3s, and
 * a check made while the first still shows would find two, or take the first for the second's.
 */
export async function toastGone(page: Page, text: string) {
  await expect(toast(page, text)).toHaveCount(0);
}

/** listening is whether something accepts connections on this port of localhost. */
export function listening(port: number): Promise<boolean> {
  return new Promise((done) => {
    const socket = dial(port, "localhost");
    socket.once("connect", () => {
      socket.destroy();
      done(true);
    });
    socket.once("error", () => done(false));
  });
}

/**
 * exportedSize is the size a chart's exported image has: twice the chart's on the page in CSS pixels, as Chart.js
 * laid it out, in whole pixels as its canvas takes them, since a pane's height is not always whole.
 */
export function exportedSize(page: Page) {
  return page.locator("wa-chart").evaluate((el) => {
    const { width, height } = (el as unknown as { chart: { width: number; height: number } }).chart;
    return { width: Math.floor(width * 2), height: Math.floor(height * 2) };
  });
}

/**
 * still waits until no part of a component moves. A menu grows as it opens and a fold pushes down what is below it, and
 * a click is aimed where its target is at the time: one made early lands on what has moved there.
 */
async function still(component: Locator) {
  await expect
    .poll(() =>
      component.evaluate((el) =>
        [...el.shadowRoot!.querySelectorAll("*")].every((e) => e.getAnimations().length === 0),
      ),
    )
    .toBe(true);
}

/** unfold opens a fold by its summary, and waits until it is open. */
export async function unfold(within: Locator, summary: string) {
  const fold = within.locator("wa-details").filter({ hasText: summary });
  await fold.getByText(summary).click();
  await expect(fold).toHaveAttribute("open");
  await still(fold);
}

/** exportChart picks one of the Export menus of a chart, or of an ER diagram, then a backdrop in it. */
export async function exportChart(
  page: Page,
  menu: "Download PNG" | "Copy image" | "Download SVG",
  backdrop: string,
) {
  // Exactly Export: a tab's close button is named for its title, which may say the word too.
  await page.getByRole("button", { name: "Export", exact: true }).click();
  const item = page.getByRole("menuitem", { name: menu });
  await expect(item).toBeVisible();
  await still(item.locator("xpath=ancestor::wa-dropdown"));
  await item.click();
  await still(item);
  // Within the item picked: a submenu the pointer opened on its way there may still be closing, its backdrops
  // named the same.
  await item.getByRole("menuitem", { name: backdrop, exact: true }).click();
}

/** pngOf reads a downloaded file as a PNG: its size from the IHDR chunk, which the signature must precede. */
export function pngOf(file: Buffer) {
  expect(file.subarray(0, 8)).toEqual(
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
  );
  return { width: file.readUInt32BE(16), height: file.readUInt32BE(20) };
}

/**
 * pixels decodes a PNG in the page: its top-left pixel, the share of pixels unlike it, which is the drawing, and how
 * light those are on average, from 0 to 255. Given an area, it reads that part of the image alone.
 */
export function pixels(
  page: Page,
  file: Buffer,
  area?: { x: number; y: number; width: number; height: number },
) {
  return page.evaluate(
    async ({ base64, area }) => {
      const bytes = Uint8Array.from(atob(base64), (c) => c.charCodeAt(0));
      const bitmap = await createImageBitmap(new Blob([bytes], { type: "image/png" }));
      const canvas = new OffscreenCanvas(bitmap.width, bitmap.height);
      const context = canvas.getContext("2d")!;
      context.drawImage(bitmap, 0, 0);
      const whole = { x: 0, y: 0, width: bitmap.width, height: bitmap.height };
      const { x, y, width, height } = area ?? whole;
      const { data } = context.getImageData(x, y, width, height);
      const corner = Array.from(data.subarray(0, 4));
      let unlike = 0;
      let light = 0;
      for (let i = 0; i < data.length; i += 4) {
        if (corner.some((v, j) => data[i + j] !== v)) {
          unlike++;
          light += (data[i]! + data[i + 1]! + data[i + 2]!) / 3;
        }
      }
      return { corner, drawn: unlike / (data.length / 4), light: light / Math.max(unlike, 1) };
    },
    { base64: file.toString("base64"), area },
  );
}

/** surface is a scheme's surface color as a pixel, resolved by the page's theme. */
export function surface(page: Page, scheme: "light" | "dark") {
  return page.evaluate((scheme) => {
    const probe = document.createElement("div");
    probe.className = `wa-${scheme}`;
    probe.style.backgroundColor = "var(--wa-color-surface-default)";
    document.body.append(probe);
    const color = getComputedStyle(probe).backgroundColor;
    probe.remove();
    // The theme may give the color in any notation, oklch among them: a canvas says which pixel it is.
    const canvas = document.createElement("canvas");
    canvas.width = canvas.height = 1;
    const context = canvas.getContext("2d")!;
    context.fillStyle = color;
    context.fillRect(0, 0, 1, 1);
    return [...context.getImageData(0, 0, 1, 1).data];
  }, scheme);
}

/** downloaded is a download as the page named it, and the bytes it holds. */
export async function downloaded(download: Promise<Download>) {
  const file = await download;
  return { name: file.suggestedFilename(), bytes: readFileSync(await file.path()) };
}

/** copiedImage reads the clipboard's one item as a PNG: the types it has, and the image's size. */
export function copiedImage(page: Page) {
  return page.evaluate(async () => {
    const [item] = await navigator.clipboard.read();
    const bitmap = await createImageBitmap(await item!.getType("image/png"));
    return { types: item!.types, width: bitmap.width, height: bitmap.height };
  });
}

/**
 * askReporting answers the page's GetReporting as a copy that has not answered the reporting screen, so it opens on
 * a server whose config answered it: nothing is saved unless Continue is pressed.
 */
export async function askReporting(page: Page) {
  await page.route(/\/dbselect\.v1\.ReportingService\/GetReporting\b/, (route) =>
    route.fulfill({ json: { reporting: { sends: true, dir: "/tmp/dbselect/reports" } } }),
  );
}

/** answerLicense has GetLicense report a state the server would reach only with time, so nothing is saved. */
export async function answerLicense(page: Page, status: object) {
  await page.route(/\/dbselect\.v1\.LicenseService\/GetLicense\b/, (route) =>
    route.fulfill({ json: { status } }),
  );
}

/** openSupport opens the app menu's form of a bug report or a feature request. */
export async function openSupport(page: Page, item: "Report a bug" | "Request a feature") {
  await appMenu(page, item);
  const form = openDialog(page, item);
  await expect(form.getByRole("button", { name: "Send" })).toBeVisible();
  return form;
}

/** writeSupport writes a bug report in the Support menu's form and sends it. */
export async function writeSupport(page: Page, title: string, text: string) {
  const form = await openSupport(page, "Report a bug");
  await form.getByRole("textbox", { name: /^Title/ }).fill(title);
  await form.getByRole("textbox", { name: /^Text/ }).fill(text);
  await form.getByRole("button", { name: "Send" }).click();
  await expect(form).toHaveCount(0);
}

/** convertInto opens the conversion of a file's schema into one of an open connection, and answers its bar. */
export async function convertInto(page: Page, schema: string, connection: string, target: string) {
  await connectionMenu(page, "Convert to a database…");
  const dialog = openDialog(page, `Convert ${schema} to another database`);
  await dialog.getByRole("combobox", { name: "Target" }).click();
  await dialog.locator(`wa-option[value="${connection}"]`).click();
  await dialog.getByRole("button", { name: "Continue" }).click();
  await page.waitForURL(new RegExp(`/c/${connection}/convert`));
  await pick(page, "Target schema", target);
  return page.getByRole("region", { name: "What is converted" });
}
