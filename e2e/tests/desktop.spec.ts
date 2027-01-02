import { spawn } from "node:child_process";
import { once } from "node:events";
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { createServer } from "node:http";
import { createRequire } from "node:module";
import type { AddressInfo } from "node:net";
import { dirname, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

import {
  _electron as electron,
  type ElectronApplication,
  expect,
  type Page,
  test,
  type TestInfo,
} from "@playwright/test";

import {
  desktopConfigPath,
  desktopPort,
  savedSQLiteName,
  sqliteFile,
  tlsDir,
  toolsDir,
} from "../playwright.config";
import {
  appMenu,
  chooseEngine,
  checkedChanges,
  connectOnce,
  connectionMenu,
  databaseTools,
  exportChart,
  listening,
  openDialog,
  openSupport,
  openTable,
  parquetFixture,
  pendingBar,
  pngOf,
  runQuery,
  savedCard,
  searchPalette,
  exportedSize,
  stageEdit,
  toast,
  toolDialog,
} from "./helpers";

const desktopDir = resolve(import.meta.dirname, "../../desktop");
const dumpFolder = resolve(
  import.meta.dirname,
  "../../internal/engine/files/testdata/dumps/small-folder",
);
const electronPath = createRequire(join(desktopDir, "package.json"))("electron") as string;
// The window's page, which the shell serves from the binary through a pipe.
const appURL = /^dbselect:\/\/app\//;

// One shell at a time: it holds a single-instance lock and the binary's MCP port.
test.describe.configure({ mode: "serial" });

let shell: ElectronApplication;
let configHome: string;

// In a Wayland session Electron draws on the desktop's compositor, whatever DISPLAY says. Under xvfb-run the
// window belongs on the virtual X display: the switch puts it there.
const display = process.platform === "linux" ? ["--ozone-platform=x11"] : [];

// launch starts the shell on the config file at config, its binary's and its own.
async function launch(config: string, ...files: string[]): Promise<void> {
  shell = await electron.launch({
    executablePath: electronPath,
    args: [...display, desktopDir, ...files],
    env: shellEnv(config),
  });
  // Electron shows an error nothing caught in a box that freezes the window, and no other check would see it.
  await shell.evaluate(() => {
    const thrown = ((globalThis as Record<string, unknown>).thrown = [] as string[]);
    process.on("uncaughtException", (error) => thrown.push(String(error.stack)));
  });
}

/** shellEnv is what the shell is started with: its config file, and a profile of its own. */
function shellEnv(config: string) {
  // Without WAYLAND_DISPLAY a toolkit beneath Electron does not find the compositor either.
  const { WAYLAND_DISPLAY: _, ...inherited } = process.env;
  return { ...inherited, DBSELECT_CONFIG: config, XDG_CONFIG_HOME: configHome };
}

// startAgain starts the shell as the system does, with nothing attached to it.
function startAgain(config: string, ...files: string[]) {
  // Playwright starts Electron without its sandbox on Linux, which a development install of it cannot have.
  const unboxed = process.platform === "linux" ? ["--no-sandbox"] : [];
  const started = spawn(electronPath, [...unboxed, ...display, desktopDir, ...files], {
    env: shellEnv(config),
    stdio: ["ignore", "ignore", "pipe"],
  });
  let said = "";
  started.stderr.on("data", (text) => (said += text));
  return { ended: once(started, "exit"), said: () => said, stop: () => started.kill() };
}

test.beforeEach(async ({}, testInfo) => {
  // Its own profile, so a dbSelect the developer has open neither holds the lock nor shares storage.
  configHome = testInfo.outputPath("config");
  await launch(desktopConfigPath);
});

test.afterEach(async () => {
  // A test that quits the shell leaves nothing to ask.
  const thrown = await uncaught().catch(() => []);
  await shell?.close();
  expect(thrown).toEqual([]);
});

// uncaught is every error the shell's main process threw and nothing caught.
const uncaught = () =>
  shell.evaluate(() => (globalThis as Record<string, unknown>).thrown as string[]);

// connectScreen is the shell's window once the connect screen, where it starts, has drawn.
async function connectScreen(): Promise<Page> {
  const window = await shell.firstWindow();
  await expect(window.getByRole("heading", { name: "Connect to a database" })).toBeVisible();
  return window;
}

// connectSQLite opens the saved SQLite connection from its card on the connect screen.
async function connectSQLite(window: Page): Promise<void> {
  await savedCard(window, savedSQLiteName)
    .getByRole("button", { name: "Connect", exact: true })
    .click();
}

// saveDownloadsTo stands in for the OS save dialog a download opens, telling the main process where the file goes,
// as the dialog would.
async function saveDownloadsTo(path: string): Promise<void> {
  rmSync(path, { force: true });
  await shell.evaluate(({ session }, path) => {
    session.defaultSession.on(
      "will-download",
      (_event: unknown, item: { setSavePath(path: string): void }) => item.setSavePath(path),
    );
  }, path);
}

test("starts its binary and shows the connect screen from it", async () => {
  const window = await connectScreen();
  expect(window.url()).toMatch(appURL);
  await expect(savedCard(window, savedSQLiteName)).toBeVisible();
  expect(await shell.evaluate(({ app }) => app.getPath("userData"))).toBe(
    join(configHome, "dbselect", "desktop"),
  );
  // Electron reports the window system it chose: a window on the developer's desktop would say wayland.
  if (process.platform === "linux") {
    expect(
      await shell.evaluate(({ app }) => app.commandLine.getSwitchValue("ozone-platform")),
    ).toBe("x11");
  }
});

test("the menu bar is hidden and its shortcuts still work", async () => {
  await connectScreen();
  const shown = () =>
    shell.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0]!.isMenuBarVisible());
  expect(await shown()).toBe(false);
  await shell.evaluate(({ BrowserWindow }) => {
    const page = BrowserWindow.getAllWindows()[0]!.webContents;
    page.sendInputEvent({ type: "keyDown", keyCode: "-", modifiers: ["control"] });
    page.sendInputEvent({ type: "keyUp", keyCode: "-", modifiers: ["control"] });
  });
  await expect
    .poll(() =>
      shell.evaluate(({ BrowserWindow }) =>
        BrowserWindow.getAllWindows()[0]!.webContents.getZoomLevel(),
      ),
    )
    .toBeLessThan(0);
});

test("the window reaches nothing but its server", async () => {
  const hits: string[] = [];
  const other = createServer((request, response) => {
    hits.push(request.url ?? "");
    response.end("reached");
  });
  await new Promise<void>((done) => other.listen(0, "localhost", done));
  const otherURL = `http://localhost:${(other.address() as AddressInfo).port}/`;
  try {
    const window = await connectScreen();

    const fetched = await window.evaluate(
      (url) =>
        fetch(url).then(
          () => "reached",
          () => "refused",
        ),
      otherURL,
    );
    expect(fetched).toBe("refused");
    expect(await window.evaluate((url) => globalThis.open(url) === null, otherURL)).toBe(true);

    const navigated = window.waitForEvent("framenavigated", { timeout: 1_000 }).then(
      () => true,
      () => false,
    );
    await window.evaluate((url) => {
      location.href = url;
    }, otherURL);
    expect(await navigated).toBe(false);
    expect(window.url()).toMatch(appURL);
    expect(hits).toEqual([]);
  } finally {
    other.close();
  }
});

test("Docs opens one window of their own, and closing the app's window quits", async () => {
  const window = await connectScreen();
  const opened = shell.waitForEvent("window");
  await appMenu(window, "Docs");
  const docs = await opened;
  await expect(docs.getByRole("heading", { level: 1, name: "Getting started" })).toBeVisible();
  expect(docs.url()).toMatch(appURL);

  const reloaded = docs.waitForEvent("load");
  await appMenu(window, "Docs");
  await reloaded;
  expect(await shell.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows().length)).toBe(2);

  await window.close();
  await expect.poll(() => listening(desktopPort)).toBe(false);
});

test("a docs figure enlarges, zooms, and closes in the docs' window, by keyboard and by pointer, reaching only its server", async () => {
  const window = await connectScreen();
  const opened = shell.waitForEvent("window");
  await appMenu(window, "Docs");
  const docs = await opened;
  const requested: string[] = [];
  docs.on("request", (request) => requested.push(request.url()));
  await docs.locator(".docs-sidebar").getByRole("link", { name: "Tables", exact: true }).click();
  await expect(docs.getByRole("heading", { level: 1, name: "Tables" })).toBeVisible();

  const trigger = docs.getByRole("link", { name: "The Database view expanded" });
  const lightbox = docs.locator("wa-lightbox", { has: trigger });
  const zoomed = () => lightbox.evaluate((box) => box.matches(":state(zoomed)"));
  const dialog = docs.getByRole("dialog", { name: "Screenshot" });
  // A key or a click lands only once the opening animation ends, so each open waits for the lightbox to say so.
  const shown = () =>
    lightbox.evaluate(
      (box) => new Promise((done) => box.addEventListener("wa-after-show", done, { once: true })),
    );
  await expect.poll(() => docs.evaluate(() => !!customElements.get("wa-lightbox"))).toBe(true);

  await trigger.focus();
  let lightboxShown = shown();
  await docs.keyboard.press("Enter");
  await lightboxShown;
  await docs.keyboard.press("=");
  await expect.poll(zoomed).toBe(true);
  await docs.keyboard.press("0");
  await expect.poll(zoomed).toBe(false);
  await docs.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await expect(trigger).toBeFocused();

  lightboxShown = shown();
  await trigger.click();
  await lightboxShown;
  await dialog.getByRole("button", { name: "Zoom in" }).click();
  await expect.poll(zoomed).toBe(true);
  await dialog.getByRole("button", { name: "Zoom out" }).click();
  await expect.poll(zoomed).toBe(false);
  // Zooming out eases the picture back to fit, and a click on the picture is no click on the backdrop.
  const image = dialog.locator('[part~="image"]');
  const width = await docs.evaluate(() => innerWidth);
  await expect.poll(async () => (await image.boundingBox())?.width ?? width).toBeLessThan(width);
  const box = (await image.boundingBox())!;
  await docs.mouse.click(box.x / 2, box.y + box.height / 2);
  await expect(dialog).toBeHidden();

  expect(requested.filter((url) => !/^(dbselect:\/\/app\/|data:|blob:)/.test(url))).toEqual([]);
});

test("the support form's link hands the site's support page to the system's browser, in no window of the app", async () => {
  await shell.evaluate(({ shell }) => {
    const handed: string[] = [];
    Object.assign(globalThis, { handed });
    shell.openExternal = async (url: string) => void handed.push(url);
  });
  const window = await shell.firstWindow();
  const form = await openSupport(window, "Report a bug");
  await form.getByRole("link", { name: "dbselect.app/support" }).click();
  await expect
    .poll(() => shell.evaluate(() => (globalThis as unknown as { handed: string[] }).handed))
    .toEqual(["https://dbselect.app/support"]);
  expect(await shell.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows().length)).toBe(1);
  await form.getByRole("button", { name: "Cancel" }).click();
  await expect(form).toHaveCount(0);
});

/** Asked is what an OS file dialog was opened with: its title and the extensions it shows first. */
interface Asked {
  title: string;
  shown: string[];
}

/**
 * answerOpenDialogs stands in for the OS file dialog in the main process, answering each dialog by its title with a
 * path, and gives what each one was asked for, in order.
 */
async function answerOpenDialogs(paths: Record<string, string>): Promise<() => Promise<Asked[]>> {
  await shell.evaluate(({ dialog }, paths) => {
    const asked: Asked[] = [];
    Object.assign(globalThis, { asked });
    dialog.showOpenDialog = async (
      _window: unknown,
      { title = "", filters = [] }: { title?: string; filters?: { extensions: string[] }[] },
    ) => {
      asked.push({ title, shown: filters[0]?.extensions ?? [] });
      const path = paths[title];
      return { canceled: !path, filePaths: path ? [path] : [] };
    };
  }, paths);
  return () => shell.evaluate(() => (globalThis as unknown as { asked: Asked[] }).asked);
}

test("the OS file dialog opens a SQLite file", async () => {
  const asked = await answerOpenDialogs({ "Open a database file": sqliteFile });
  const window = await shell.firstWindow();
  await window.getByRole("button", { name: "New connection" }).click();
  await chooseEngine(window, "SQLite");
  const form = window.locator("form.connection-form");

  await form.getByRole("button", { name: "Browse…" }).click();
  await expect(form.getByRole("textbox", { name: "Database file" })).toHaveValue(sqliteFile);
  expect(await asked()).toEqual([
    { title: "Open a database file", shown: ["db", "sqlite", "sqlite3", "db3"] },
  ]);
  await connectOnce(window);
  await openTable(window, "main", "e2e_customers");
  await expect(window.getByText("customer_001")).toBeVisible();
});

/** csvFiles writes two CSV files under the test's own folder. */
function csvFiles(testInfo: TestInfo): [string, string] {
  const folder = testInfo.outputPath("files");
  mkdirSync(folder, { recursive: true });
  const paths: [string, string] = [join(folder, "my orders.csv"), join(folder, "customers.csv")];
  writeFileSync(paths[0], "id,customer\n1,Ann\n2,Bob\n");
  writeFileSync(paths[1], "name,city\nAnn,Paris\n");
  return paths;
}

const fileTable = (window: Page, name: string) =>
  window.getByRole("treeitem", { name, exact: true });

const pageRange = (window: Page) => window.locator(".pager-range");

test("the OS file dialog opens several CSV files together", async ({}, testInfo) => {
  const window = await connectScreen();
  const files = csvFiles(testInfo);
  await shell.evaluate(({ dialog }, files) => {
    dialog.showOpenDialog = ((_window: unknown, options: object) => {
      Object.assign(globalThis, { options });
      return Promise.resolve({ canceled: false, filePaths: files });
    }) as unknown as typeof dialog.showOpenDialog;
  }, files);
  await window.getByRole("button", { name: "Open files" }).click();
  await expect(pageRange(window)).toHaveText("1–2 of 2");
  await expect(fileTable(window, "my orders")).toBeVisible();
  await expect(fileTable(window, "customers")).toBeVisible();
  expect(
    await shell.evaluate(() => (globalThis as unknown as { options: unknown }).options),
  ).toMatchObject({
    title: "Open files",
    properties: ["openFile", "multiSelections"],
    filters: [
      {
        name: "Data files, dumps, backups, and Access databases",
        extensions: [
          "csv",
          "tsv",
          "tab",
          "psv",
          "txt",
          "xlsx",
          "xlsm",
          "xlsb",
          "xls",
          "ods",
          "json",
          "jsonl",
          "ndjson",
          "geojson",
          "dbf",
          "accdb",
          "mdb",
          "sql",
          "dump",
          "gz",
          "zst",
          "lz4",
          "bz2",
          "xz",
          "backup",
          "bak",
          "dmp",
          "tar",
          "dat",
        ],
      },
      { name: "All files", extensions: ["*"] },
    ],
  });
});

test("a folder opens every data file directly in it", async ({}, testInfo) => {
  const window = await connectScreen();
  const [first] = csvFiles(testInfo);
  writeFileSync(join(dirname(first), "events.json"), '[{"id":1},{"id":2},{"id":3}]');
  await answerOpenDialogs({ "Choose a folder": dirname(first) });
  await searchPalette(window, "Open a folder");
  await window.keyboard.press("Enter");
  await expect(fileTable(window, "customers")).toBeVisible();
  await expect(fileTable(window, "my orders")).toBeVisible();
  await fileTable(window, "events").click();
  await expect(pageRange(window)).toHaveText("1–3 of 3");
});

test("a dump's folder opens by the folder dialog, as a dump", async () => {
  const window = await connectScreen();
  await answerOpenDialogs({ "Choose a folder": dumpFolder });
  await searchPalette(window, "Open a dump folder");
  await window.keyboard.press("Enter");
  await expect(window.getByText("Whole: it ends as pg_dump ends a dump.")).toBeVisible();
});

test("a file dropped on the window opens, and one dropped on open files joins them", async ({}, testInfo) => {
  const window = await connectScreen();
  const [first, second] = csvFiles(testInfo);
  const devtools = await window.context().newCDPSession(window);
  const drag = (type: "dragEnter" | "dragOver" | "drop", file: string) =>
    devtools.send("Input.dispatchDragEvent", {
      type,
      x: 400,
      y: 300,
      data: { items: [], files: [file], dragOperationsMask: 1 },
    });
  // A drag held over the window says so again and again, and the veil goes once it stops.
  const drop = async (file: string, veil: string) => {
    await drag("dragEnter", file);
    let held = true;
    const holding = (async () => {
      while (held) {
        await drag("dragOver", file);
        await new Promise((resume) => setTimeout(resume, 50));
      }
    })();
    await expect(window.getByText(veil, { exact: true })).toBeVisible();
    held = false;
    await holding;
    await drag("drop", file);
  };
  await drop(first, "Drop to open");
  await expect(pageRange(window)).toHaveText("1–2 of 2");
  await expect(window.locator(".drop-veil")).toHaveCount(0);

  await drop(second, "Drop to add to these files");
  await expect(pageRange(window)).toHaveText("1–1 of 1");
  await expect(fileTable(window, "my orders")).toBeVisible();

  // A dump's folder among open files is a connection by itself.
  await drop(dumpFolder, "Drop to add to these files");
  await expect(window.getByText("Whole: it ends as pg_dump ends a dump.")).toBeVisible();
});

test("the files the shell is started with open, and a second start's join the first's window", async ({}, testInfo) => {
  await shell.close();
  const [first, second] = csvFiles(testInfo);
  await launch(desktopConfigPath, first);
  const window = await shell.firstWindow();
  await expect(pageRange(window)).toHaveText("1–2 of 2");

  // The system's Open with names a file by its URL on some desktops.
  const again = startAgain(
    desktopConfigPath,
    "file://elsewhere/gone.csv",
    pathToFileURL(second).href,
  );
  // It ends once it has handed its file over.
  expect(await again.ended, again.said()).toEqual([0, null]);
  await expect(pageRange(window)).toHaveText("1–1 of 1");
  await expect(fileTable(window, "my orders")).toBeVisible();
});

test("Browse… beside a client certificate and beside its key fills each from the OS file dialog", async () => {
  const certificate = join(tlsDir, "client.pem");
  const key = join(tlsDir, "client.key");
  const asked = await answerOpenDialogs({
    "Choose the client certificate": certificate,
    "Choose the client key": key,
  });
  const window = await shell.firstWindow();
  await window.getByRole("button", { name: "New connection" }).click();
  await chooseEngine(window, "Trino");
  const fields = window.getByRole("tabpanel", { name: "Fields" });
  await fields.getByRole("combobox", { name: "TLS" }).click();
  await window.getByRole("option", { name: "require" }).click();
  const path = (label: string) => fields.getByRole("textbox", { name: label });
  const browse = (label: string) =>
    fields
      .locator(".file-field")
      .filter({ has: window.getByRole("textbox", { name: label }) })
      .getByRole("button", { name: "Browse…" });

  await browse("Client certificate").click();
  await expect(path("Client certificate")).toHaveValue(certificate);
  await expect(path("Client key")).toHaveValue("");
  await browse("Client key").click();
  await expect(path("Client key")).toHaveValue(key);
  await expect(path("Client certificate")).toHaveValue(certificate);
  expect(await asked()).toEqual([
    { title: "Choose the client certificate", shown: ["pem", "crt", "cer"] },
    { title: "Choose the client key", shown: ["pem", "key"] },
  ]);
});

/** Saved is what an OS save dialog was opened with: its title, the name it starts from, and the files it shows. */
interface Saved {
  title: string;
  name: string;
  shown: string[];
}

/**
 * answerSaveDialogs stands in for the OS save dialog in the main process, answering each with a path, as a
 * customer who agreed to replace the file there, and gives what each was asked for.
 */
async function answerSaveDialogs(path: string): Promise<() => Promise<Saved[]>> {
  await shell.evaluate(({ dialog }, path) => {
    const saved: Saved[] = [];
    Object.assign(globalThis, { saved });
    dialog.showSaveDialog = async (
      _window: unknown,
      {
        title = "",
        defaultPath = "",
        filters = [],
      }: { title?: string; defaultPath?: string; filters?: { extensions: string[] }[] },
    ) => {
      saved.push({ title, name: defaultPath, shown: filters[0]?.extensions ?? [] });
      return { canceled: false, filePath: path };
    };
  }, path);
  return () => shell.evaluate(() => (globalThis as unknown as { saved: Saved[] }).saved);
}

/** today is the day as a file's name holds it. */
function today(): string {
  const day = new Date();
  const two = (n: number) => String(n).padStart(2, "0");
  return `${day.getFullYear()}-${two(day.getMonth() + 1)}-${two(day.getDate())}`;
}

test("Dump… writes the file the OS save dialog names, over one that is there, and Restore… reads the one the OS file dialog names", async ({}, testInfo) => {
  const file = testInfo.outputPath("e2e.sql");
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, "what the customer agreed to replace");
  const saved = await answerSaveDialogs(file);
  const asked = await answerOpenDialogs({ "Choose the dump to restore": file });
  const window = await shell.firstWindow();
  await connectSQLite(window);
  await expect(window.getByRole("link", { name: /Query \d+/ })).toBeVisible();

  const dump = await toolDialog(window, "Dump…");
  await dump.getByRole("button", { name: "Choose file…" }).click();
  await expect(dump.getByRole("textbox", { name: /^File/ })).toHaveValue(file);
  // The dialog starts from the database's name and the day, and shows the format's files.
  expect(await saved()).toEqual([
    { title: "Save the dump as", name: `e2e-${today()}.sql`, shown: ["sql"] },
  ]);
  await dump.getByRole("button", { name: "Dump", exact: true }).click();
  await expect(dump.getByText(/^Dumped /)).toBeVisible({ timeout: 60_000 });
  expect(readFileSync(file, "utf8")).toContain("customer_001");
  await window.keyboard.press("Escape");
  await expect(window.locator("wa-dialog.tool-dialog[open]")).toHaveCount(0);

  const restore = await toolDialog(window, "Restore…");
  await restore.getByRole("button", { name: "Choose file…" }).click();
  await expect(restore.getByRole("textbox", { name: /^File/ })).toHaveValue(file);
  expect(await asked()).toEqual([
    {
      title: "Choose the dump to restore",
      shown: ["dump", "sql", "bacpac", "archive", "fbk", "dmp", "gz"],
    },
  ]);
});

test("Write migration… writes both files the OS save dialog names, over ones that are there, and keeps a down it never asked about", async ({}, testInfo) => {
  const [snapshot, up, down] = ["now.schema.json", "9.up.sql", "9.down.sql"].map((name) =>
    testInfo.outputPath(name),
  ) as [string, string, string];
  mkdirSync(dirname(up), { recursive: true });
  const replaced = "-- what the customer agreed to replace";
  for (const file of [snapshot, up, down]) {
    writeFileSync(file, replaced);
  }
  const window = await shell.firstWindow();
  await connectSQLite(window);
  await runQuery(window, "CREATE TABLE e2e_migrated (id INTEGER PRIMARY KEY, name TEXT)");
  await answerSaveDialogs(snapshot);
  await connectionMenu(window, "Save schema snapshot…");
  const saving = openDialog(window, "Save a schema snapshot");
  await saving.getByRole("button", { name: "Choose file…" }).click();
  await saving.getByRole("button", { name: "Save snapshot" }).click();
  await expect(toast(window, "Saved a snapshot of main to now.schema.json")).toBeVisible();
  await runQuery(window, "DROP TABLE e2e_migrated");

  await answerOpenDialogs({ "Choose the schema snapshot": snapshot });
  await searchPalette(window, "Compare with a schema snapshot");
  await window.keyboard.press("Enter");
  await expect(window.getByRole("checkbox", { name: "Add table e2e_migrated" })).toBeChecked();
  await checkedChanges(window).getByRole("button", { name: "Write migration…" }).click();
  const dialog = openDialog(window, "Write migration");
  const choose = dialog.getByRole("button", { name: "Choose file…" });
  const write = dialog.getByRole("button", { name: "Write both files" });
  const savedUp = await answerSaveDialogs(up);
  await choose.first().click();
  await expect(dialog.getByRole("textbox", { name: "Up file" })).toHaveValue(up);
  await expect(dialog.getByRole("textbox", { name: "Down file" })).toHaveValue(down);
  expect(await savedUp()).toEqual([
    { title: "Save the migration as", name: "main.up.sql", shown: ["sql"] },
  ]);
  await write.click();
  await expect(dialog.getByText("The migration was not written")).toBeVisible();
  expect([readFileSync(up, "utf8"), readFileSync(down, "utf8")]).toEqual([replaced, replaced]);

  const savedDown = await answerSaveDialogs(down);
  await choose.last().click();
  await expect
    .poll(savedDown)
    .toEqual([{ title: "Save the migration as", name: "9.down.sql", shown: ["sql"] }]);
  await write.click();
  await expect(toast(window, "Wrote 9.up.sql and 9.down.sql. Nothing was run.")).toBeVisible();
  expect(readFileSync(up, "utf8")).toContain("CREATE TABLE");
  expect(readFileSync(down, "utf8")).toContain("DROP TABLE");
  expect(readFileSync(up, "utf8") + readFileSync(down, "utf8")).not.toContain(replaced);
});

test("Export all rows to file… writes a statement's rows to the file the OS save dialog names, over one that is there", async ({}, testInfo) => {
  const file = testInfo.outputPath("rows.csv");
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, "what the customer agreed to replace");
  const saved = await answerSaveDialogs(file);
  const window = await shell.firstWindow();
  await connectSQLite(window);
  await runQuery(window, "SELECT name FROM e2e_customers ORDER BY name LIMIT 3");
  await expect(window.getByText("customer_003")).toBeVisible();
  await window.getByRole("button", { name: "Export" }).click();
  await window.getByRole("menuitem", { name: /^Export all rows to file…/ }).click();
  const dialog = openDialog(window, "Export all rows to file");
  await dialog.getByRole("button", { name: "Choose file…" }).click();
  await expect(dialog.getByRole("textbox", { name: /^File/ })).toHaveValue(file);
  expect(await saved()).toEqual([
    { title: "Export the rows to", name: `e2e-${today()}-rows.csv`, shown: ["csv"] },
  ]);
  await dialog.getByRole("button", { name: "Export", exact: true }).click();
  await expect(dialog.getByText("Exported 3 rows")).toBeVisible();
  expect(readFileSync(file, "utf8")).toBe(
    "name\r\ncustomer_001\r\ncustomer_002\r\ncustomer_003\r\n",
  );
});

test("a Parquet file chosen in the window is read where it is on the disk", async () => {
  const window = await connectScreen();
  await connectSQLite(window);
  await openTable(window, "main", "e2e_imports");
  await window.getByRole("button", { name: "Import", exact: true }).click();
  const dialog = window.locator("wa-dialog[open]");
  await dialog.locator("wa-file-input input[type=file]").setInputFiles(parquetFixture);
  await expect(dialog.getByText("DECIMAL(18,4)")).toBeVisible();
  await dialog.getByRole("button", { name: "Cancel" }).click();
});

test("Browse… names a database tool by the OS file dialog, and the AI clients' dump folder by the OS folder dialog, saved as it is chosen", async ({}, testInfo) => {
  const folder = testInfo.outputPath("dumps");
  mkdirSync(folder, { recursive: true });
  // A tool the shell's config names no path for, so the one chosen is an edit to discard.
  const tool = join(toolsDir, "gbak");
  const asked = await answerOpenDialogs({
    "Choose the database tool": tool,
    "Choose a folder": folder,
  });
  const window = await shell.firstWindow();
  await appMenu(window, "Settings");
  const tools = await databaseTools(window);
  await tools.getByRole("button", { name: "Browse… for gbak", exact: true }).click();
  await expect(tools.getByRole("textbox", { name: "gbak path", exact: true })).toHaveValue(tool);
  await window.getByRole("button", { name: "Discard" }).click();

  await window.getByRole("link", { name: "AI clients", exact: true }).click();
  await window.getByRole("button", { name: "Browse…", exact: true }).click();
  await expect(toast(window, `AI clients' dumps go in ${folder}`)).toBeVisible();
  await expect(window.getByRole("textbox", { name: "Dump folder" })).toHaveValue(folder);
  expect(JSON.parse(readFileSync(desktopConfigPath, "utf8"))).toMatchObject({
    mcpDumpFolder: folder,
  });
  expect((await asked()).map((dialog) => dialog.title)).toEqual([
    "Choose the database tool",
    "Choose a folder",
  ]);
});

test("a query's rows stream to the window through the pipe", async () => {
  const window = await shell.firstWindow();
  await connectSQLite(window);
  await runQuery(window, "SELECT name FROM e2e_customers ORDER BY name LIMIT 3");
  await expect(window.getByText("customer_003")).toBeVisible();
  await expect(window.getByText("customer_004")).toHaveCount(0);
});

test("an answer the window gives up on partway leaves the shell with no error", async () => {
  const window = await connectScreen();
  const read = await window.evaluate(async () => {
    const scripts = (await (await fetch("/")).text()).match(/\/assets\/[\w.-]+\.js/g) ?? [];
    let bytes = 0;
    for (const script of scripts) {
      const answer = await fetch(script, { cache: "no-store" });
      const reader = answer.body!.getReader();
      bytes += (await reader.read()).value?.length ?? 0;
      await reader.cancel();
    }
    return bytes;
  });
  expect(read).toBeGreaterThan(0);
  await expect(savedCard(window, savedSQLiteName)).toBeVisible();
});

test("an export is saved to a file of the customer's choosing", async () => {
  const saved = join(dirname(desktopConfigPath), "exported.json");
  await saveDownloadsTo(saved);
  const window = await shell.firstWindow();
  await appMenu(window, "Settings");
  await window.getByRole("link", { name: "Config file", exact: true }).click();
  await window.getByRole("button", { name: "Export" }).click();
  await expect
    .poll(() => existsSync(saved) && readFileSync(saved, "utf8"))
    .toContain(savedSQLiteName);
});

test("a chart is saved as a PNG of the customer's choosing and copied as an image", async () => {
  const saved = join(dirname(desktopConfigPath), "chart.png");
  await saveDownloadsTo(saved);
  await shell.evaluate(({ clipboard }) => clipboard.clear());
  const window = await shell.firstWindow();
  await connectSQLite(window);
  await runQuery(window, "SELECT name, id FROM e2e_customers ORDER BY id LIMIT 3");
  await window.getByRole("radio", { name: "Chart" }).click();
  await expect(window.locator("wa-chart canvas")).toBeVisible();
  const doubled = await exportedSize(window);

  await exportChart(window, "Download PNG", "Light");
  await expect.poll(() => (existsSync(saved) ? readFileSync(saved).length : 0)).toBeGreaterThan(24);
  expect(pngOf(readFileSync(saved))).toEqual(doubled);

  await exportChart(window, "Copy image", "Dark");
  await expect(toast(window, "Copied the chart as an image")).toBeVisible();
  const copied = await shell.evaluate(async ({ clipboard }) => {
    const [item] = await clipboard.read();
    const image = item ? await item.getType("image/png") : undefined;
    return image && Buffer.from(await image.arrayBuffer()).toString("base64");
  });
  expect(copied, "a PNG on the system's clipboard").toBeDefined();
  expect(pngOf(Buffer.from(copied!, "base64"))).toEqual(doubled);
});

test("a window with pending changes asks before it closes, and before dbSelect quits", async () => {
  // The message box is the OS's, so the main process answers in its place: Stay twice, then Leave.
  await shell.evaluate(({ dialog }) => {
    const answers = [1, 1, 0];
    const state = globalThis as { asked?: string[] };
    state.asked = [];
    dialog.showMessageBox = ((_window: unknown, options: { message: string }) => {
      state.asked?.push(options.message);
      return Promise.resolve({ response: answers.shift() ?? 0, checkboxChecked: false });
    }) as typeof dialog.showMessageBox;
  });
  const asked = () => shell.evaluate(() => (globalThis as { asked?: string[] }).asked);
  const close = () =>
    shell.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0]?.close());
  const window = await shell.firstWindow();
  await connectSQLite(window);
  await openTable(window, "main", "e2e_customers");
  await stageEdit(window, "customer_001", "renamed");

  await close();
  await expect.poll(asked).toEqual(["Leave without committing?"]);
  await expect(pendingBar(window).getByText("1 pending change", { exact: true })).toBeVisible();

  await shell.evaluate(({ app }) => app.quit());
  await expect.poll(asked).toEqual(Array(2).fill("Leave without committing?"));
  await expect(pendingBar(window).getByText("1 pending change", { exact: true })).toBeVisible();

  await close();
  await expect.poll(() => listening(desktopPort)).toBe(false);
});

test("the binary's one port serves MCP alone, with its token", async () => {
  const window = await connectScreen();
  const port = `http://localhost:${desktopPort}`;
  const app = await fetch(`${port}/dbselect.v1.ConfigService/GetSettings`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: "{}",
  });
  expect(app.status).toBe(404);
  const mcp = await fetch(`${port}/mcp`, {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json, text/event-stream" },
    body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/list" }),
  });
  expect(mcp.status).toBe(401);
  const token = await window.evaluate(async () => {
    const response = await fetch("/dbselect.v1.ConfigService/GetMcpToken", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: "{}",
    });
    return ((await response.json()) as { token: string }).token;
  });
  const listed = await fetch(`${port}/mcp`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      Accept: "application/json, text/event-stream",
      Authorization: `Bearer ${token}`,
    },
    body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/list" }),
  });
  expect(listed.status).toBe(200);
});

// ownReports starts the shell again on a copy of the config file in the test's own directory, so the crashes it
// leaves reach no other test, and answers the reports folder beside it.
async function ownReports(testInfo: { outputPath: (name: string) => string }): Promise<string> {
  // A quit by the debugger while Electron makes its window crashes Electron.
  await connectScreen();
  await shell.close();
  const dir = testInfo.outputPath("own");
  mkdirSync(dir, { recursive: true });
  const config = join(dir, "config.json");
  copyFileSync(desktopConfigPath, config);
  await launch(config);
  await connectScreen();
  return join(dir, "reports");
}

// The binary's process, as its run's header in the reports folder names it.
function binaryPID(reports: string): number {
  const [header] = readFileSync(join(reports, "crashes", "run.txt"), "utf8").split("\n");
  return (JSON.parse(header!) as { pid: number }).pid;
}

type Crash = { kind: string; message?: string; stack?: string; signal?: string };

function crashes(reports: string): Crash[] {
  return readdirSync(join(reports, "crashes"))
    .filter((name) => /^\d{8}T\d{6}Z-.*\.json$/.test(name))
    .map((name) => JSON.parse(readFileSync(join(reports, "crashes", name), "utf8")) as Crash);
}

// The box is the OS's, so the main process holds it open in its place until the test presses response, the
// button's index.
async function holdBox(): Promise<{
  shown: () => Promise<string[] | undefined>;
  detail: () => Promise<string | undefined>;
  press: (response: number) => Promise<void>;
}> {
  await shell.evaluate(({ dialog }) => {
    const state = globalThis as {
      boxes?: string[];
      detail?: string;
      press?: (response: number) => void;
    };
    state.boxes = [];
    dialog.showMessageBox = ((...args: unknown[]) => {
      const options = args.at(-1) as { message: string; buttons: string[]; detail: string };
      state.boxes?.push(`${options.message}: ${options.buttons.join(", ")}`);
      state.detail = options.detail;
      return new Promise((resolve) => {
        state.press = (response) => resolve({ response, checkboxChecked: false });
      });
    }) as typeof dialog.showMessageBox;
  });
  return {
    shown: () => shell.evaluate(() => (globalThis as { boxes?: string[] }).boxes),
    detail: () => shell.evaluate(() => (globalThis as { detail?: string }).detail),
    press: (response) =>
      shell.evaluate((_, response) => {
        (globalThis as { press?: (response: number) => void }).press?.(response);
      }, response),
  };
}

const stoppedBox = ["dbSelect stopped unexpectedly: Restart, Quit"];

test("a binary that crashes shows the box, and Restart reports its FATAL crash with a stack", async ({}, testInfo) => {
  const reports = await ownReports(testInfo);
  const box = await holdBox();
  const first = binaryPID(reports);
  process.kill(first, "SIGQUIT");
  await expect.poll(box.shown).toEqual(stoppedBox);
  await box.press(0);
  await connectScreen();
  await expect.poll(() => binaryPID(reports)).not.toBe(first);
  const [crash, ...more] = crashes(reports);
  expect(more).toEqual([]);
  expect(crash).toMatchObject({ kind: "CRASH_KIND_FATAL", message: "SIGQUIT: quit" });
  expect(crash!.stack).toContain("goroutine ");
  expect(existsSync(join(reports, "crashes", "exit.json"))).toBe(false);
});

test("a binary that refuses its config file is told of in a sentence, not in its log's line", async ({}, testInfo) => {
  const reports = await ownReports(testInfo);
  const box = await holdBox();
  const closed = shell.waitForEvent("close");
  const config = join(dirname(reports), "config.json");
  const held = JSON.parse(readFileSync(config, "utf8")) as Record<string, unknown>;
  writeFileSync(config, JSON.stringify({ ...held, version: "99.0.0" }));
  process.kill(binaryPID(reports), "SIGKILL");
  await expect.poll(box.shown).toEqual(stoppedBox);
  await box.press(0);
  await expect.poll(box.shown).toEqual([...stoppedBox, "dbSelect could not start: Quit"]);
  const detail = await box.detail();
  expect(detail).toMatch(
    /^This is dbSelect \S+, and the newer 99\.0\.0 last used its config file, /,
  );
  expect(detail).toContain(`, ${config}. Install 99.0.0 or later, or move the file away `);
  await box.press(0).catch(() => {});
  await closed;
});

test("a binary killed leaves the shell's record beside its own, which its next start reports as EXITED", async ({}, testInfo) => {
  const reports = await ownReports(testInfo);
  const box = await holdBox();
  const closed = shell.waitForEvent("close");
  process.kill(binaryPID(reports), "SIGKILL");
  await expect.poll(box.shown).toEqual(stoppedBox);
  await box.press(1).catch(() => {});
  await closed;
  const exit = JSON.parse(readFileSync(join(reports, "crashes", "exit.json"), "utf8")) as {
    code: number | null;
    signal: string | null;
  };
  expect(exit).toMatchObject({ code: null, signal: "SIGKILL" });
  expect(crashes(reports)).toEqual([]);

  await launch(join(dirname(reports), "config.json"));
  await connectScreen();
  expect(crashes(reports)).toMatchObject([
    { kind: "CRASH_KIND_EXITED", signal: "SIGKILL", message: "ended by SIGKILL" },
  ]);
});

test("a binary killed mid-query ends the query's run instead of leaving it running", async ({}, testInfo) => {
  const reports = await ownReports(testInfo);
  const window = await shell.firstWindow();
  await connectSQLite(window);
  // A count over a recursion with no end runs until something stops it.
  await runQuery(
    window,
    "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c) SELECT count(*) FROM c;",
  );
  const cancel = window.getByRole("button", { name: "Cancel", exact: true });
  await expect(cancel).toBeVisible();
  const box = await holdBox();
  const closed = shell.waitForEvent("close");
  process.kill(binaryPID(reports), "SIGKILL");
  await expect.poll(box.shown).toEqual(stoppedBox);
  await expect(cancel).toBeHidden();
  await expect(window.getByText("The statement could not be sent")).toBeVisible();
  await box.press(1).catch(() => {});
  await closed;
});

/** Told is what the spec reads and sends of Electron's Notification. */
interface Told {
  title: string;
  body: string;
  emit(event: string): void;
}

/** Shelled is a page the shell's preload script gave its bridge. */
interface Shelled {
  dbselectDesktop: { aiWritesWait(count: number, id: string, connection: string): void };
}

test("a write an AI client asks for behind other windows is told of once, by its connection alone, and a click opens it", async () => {
  const window = await connectScreen();
  await shell.evaluate(({ BrowserWindow, Notification }) => {
    const told: { title: string; body: string }[] = [];
    Object.assign(globalThis, { told });
    Notification.isSupported = () => true;
    Notification.prototype.show = function (this: Told) {
      told.push({ title: this.title, body: this.body });
      Object.assign(globalThis, { last: this });
    };
    for (const w of BrowserWindow.getAllWindows()) w.isFocused = () => false;
  });
  const wait = (count: number, id: string, connection: string) =>
    window.evaluate(
      ([count, id, connection]) =>
        (globalThis as unknown as Shelled).dbselectDesktop.aiWritesWait(count, id, connection),
      [count, id, connection] as const,
    );
  const told = () => shell.evaluate(() => (globalThis as unknown as { told: object[] }).told);
  await wait(1, "one", "prod");
  await wait(2, "two", "staging");
  await wait(1, "two", "staging");
  await wait(0, "", "");
  await expect.poll(told).toEqual(
    ["prod", "staging"].map((name) => ({
      title: `An AI client asks to write on ${name}`,
      body: "Nothing has run. Open dbSelect to approve or refuse.",
    })),
  );
  await shell.evaluate(() => (globalThis as unknown as { last: Told }).last.emit("click"));
  await expect(openDialog(window, "AI writes").getByText("Nothing waiting")).toBeVisible();
});

/** post sends the window's server body, and is the answer's status, or the error fetch gave. */
const post = (window: Page, megabytes: number) =>
  window.evaluate(
    (bytes) =>
      fetch("/dbselect.v1.ConfigService/GetSettings", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: `{"${"x".repeat(bytes)}": 1}`,
      }).then(
        (response) => response.status,
        (error: unknown) => String(error),
      ),
    megabytes << 20,
  );

test("a request as large as a long script reaches the server, and one beside it", async () => {
  const window = await connectScreen();
  expect(await Promise.all([post(window, 24), post(window, 0)])).toEqual([200, 200]);
});

test("an answer the binary's end cuts off is an error, not a whole one", async ({}, testInfo) => {
  const reports = await ownReports(testInfo);
  const window = await shell.firstWindow();
  const box = await holdBox();
  await window.evaluate(async () => {
    const response = await fetch("/dbselect.v1.ApprovalService/WatchApprovals", {
      method: "POST",
      headers: { "Content-Type": "application/connect+json", "Connect-Protocol-Version": "1" },
      body: new Uint8Array([0, 0, 0, 0, 2, 123, 125]),
    });
    const reader = response.body!.getReader();
    await reader.read();
    const rest = async () => {
      while (!(await reader.read()).done);
    };
    Object.assign(globalThis, {
      ended: rest().then(
        () => "whole",
        () => "cut off",
      ),
    });
  });
  process.kill(binaryPID(reports), "SIGKILL");
  await expect.poll(box.shown).toEqual(stoppedBox);
  expect(await window.evaluate(() => (globalThis as { ended?: Promise<string> }).ended)).toBe(
    "cut off",
  );
});

test("a page whose process dies is told of, and Reload opens it again", async () => {
  await connectScreen();
  const box = await holdBox();
  await shell.evaluate(({ BrowserWindow }) =>
    BrowserWindow.getAllWindows()[0]!.webContents.forcefullyCrashRenderer(),
  );
  await expect.poll(box.shown).toEqual(["dbSelect's window stopped unexpectedly: Reload, Quit"]);
  await box.press(0);
  const heading = () =>
    shell.evaluate(({ BrowserWindow }) => {
      const page = BrowserWindow.getAllWindows()[0]!.webContents;
      if (page.isCrashed()) return "";
      return page.executeJavaScript(
        "document.querySelector('h1, h2')?.textContent",
      ) as Promise<string>;
    });
  await expect.poll(heading).toBe("Connect to a database");
});

test("a page that hangs while its window is closed is told of, and Quit leaves it", async () => {
  const window = await connectScreen();
  const box = await holdBox();
  const hangs = window.waitForEvent("console", (message) => message.text() === "it hangs");
  await window.evaluate(
    () =>
      void setTimeout(() => {
        console.log("it hangs");
        for (;;);
      }),
  );
  await hangs;
  await shell.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0]!.close());
  await expect
    .poll(box.shown, { timeout: 30_000 })
    .toEqual(["dbSelect's window is not responding: Wait, Reload, Quit"]);
  const closed = shell.waitForEvent("close");
  await box.press(2).catch(() => {});
  await closed;
});

test("a window closed while its page is loaded again closes, and dbSelect quits", async () => {
  const window = await connectScreen();
  // The page that leaves is busy until the next one waits for its place, so it never answers the close.
  await window.evaluate(() =>
    addEventListener("beforeunload", () =>
      setTimeout(() => {
        const until = Date.now() + 1_000;
        while (Date.now() < until);
      }),
    ),
  );
  const closed = shell.waitForEvent("close");
  await shell.evaluate(({ app, BrowserWindow }) => {
    const page = BrowserWindow.getAllWindows()[0]!.webContents;
    page.once("did-start-navigation", () => setTimeout(() => app.quit(), 300));
    page.reload();
  });
  await closed;
});

test("a folder dbSelect can't write in is told of, not taken for a second start", async ({}, testInfo) => {
  await connectScreen();
  await shell.close();
  configHome = testInfo.outputPath("closed");
  mkdirSync(configHome, { mode: 0o500 });
  const started = startAgain(desktopConfigPath);
  await expect
    .poll(started.said, { timeout: 15_000 })
    .toContain(`dbSelect could not start: dbSelect keeps its files in ${configHome}`);
  started.stop();
  await started.ended;
  chmodSync(configHome, 0o700);
});

test("quitting waits for the binary, and a start meanwhile opens the app again", async ({}, testInfo) => {
  const reports = await ownReports(testInfo);
  const binary = binaryPID(reports);
  process.kill(binary, "SIGSTOP");
  await shell.evaluate(({ app }) => app.quit());
  await expect
    .poll(() => shell.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows().length))
    .toBe(0);
  const second = startAgain(join(dirname(reports), "config.json"));
  expect(await second.ended, second.said()).toEqual([0, null]);
  const opened = shell.waitForEvent("window");
  process.kill(binary, "SIGCONT");
  const window = await opened;
  await expect(window.getByRole("heading", { name: "Connect to a database" })).toBeVisible();
  expect(binaryPID(reports)).not.toBe(binary);
});

test("a shell that dies leaves nothing it started running", async () => {
  await connectScreen();
  // The close comes once no process holds the shell's pipes, which each one it started was handed.
  const closed = shell.waitForEvent("close");
  shell.process().kill("SIGKILL");
  await closed;
});

test("quitting stops the binary", async () => {
  await connectScreen();
  expect(await listening(desktopPort)).toBe(true);
  await shell.close();
  await expect.poll(() => listening(desktopPort)).toBe(false);
});
