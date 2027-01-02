// The desktop shell: starts the product's binary, speaks HTTP/2 to it over its stdin and stdout,
// and serves that to a window as dbselect://app, which can reach nothing else. The binary opens no port for it.
import {
  app,
  BrowserWindow,
  dialog,
  ipcMain,
  Menu,
  nativeTheme,
  Notification,
  powerMonitor,
  protocol,
  session,
  shell,
} from "electron";
import { execFile, spawn } from "node:child_process";
import { once } from "node:events";
import { accessSync, constants, mkdirSync, renameSync, statSync, writeFileSync } from "node:fs";
import http2 from "node:http2";
import path from "node:path";
import { createInterface } from "node:readline";
import { Duplex, pipeline, Readable } from "node:stream";
import { fileURLToPath } from "node:url";

import { fileKinds, saveKinds } from "./file-kinds.mjs";
import { whyItStopped } from "./why-it-stopped.mjs";

const BINARY_NAME = process.platform === "win32" ? "dbselect.exe" : "dbselect";
const BINARY = app.isPackaged
  ? path.join(process.resourcesPath, BINARY_NAME)
  : path.resolve(import.meta.dirname, "../bin", BINARY_NAME);
const SCHEME = "dbselect";
const HOST = "app";
const ORIGIN = `${SCHEME}://${HOST}`;
// The one origin a window may hand to the system's browser: the site, whose pages the app links to.
const SITE_ORIGIN = "https://dbselect.app";
const COPY = "clipboard-sanitized-write";
const ICON = path.join(import.meta.dirname, "icon.png");
// Connection headers HTTP/2 refuses; the pipe is its own connection.
const HOP_BY_HOP = new Set([
  "connection",
  "host",
  "keep-alive",
  "proxy-connection",
  "transfer-encoding",
  "upgrade",
]);
// A virus scanner reads the whole binary before its first start, and a slow disk takes its time.
const START_TIMEOUT_MS = 60_000;
// How long the binary has to end once its pipe is closed, longer than it gives its calls and its databases.
const STOP_TIMEOUT_MS = 15_000;
// How much the pipe may hold of requests not yet sent, in MB: more than the largest the binary reads.
const PIPE_MEMORY_MB = 512;
// How long the binary's last lines may take to arrive after its exit.
const LAST_LINES_MS = 1_000;
const KEPT_LOG_LINES = 12;
const NOT_STARTED = "dbSelect could not start";
const CUT_OFF = "dbSelect stopped before it answered";
// How long a window has to close once the system says to go.
const LEAVE_MS = 3_000;
// How long after the system said it shuts down it is taken to have changed its mind.
const SHUTDOWN_MS = 60_000;
const PORTAL = [
  "--session",
  "--dest",
  "org.freedesktop.portal.Desktop",
  "--object-path",
  "/org/freedesktop/portal/desktop",
];
// gdbus knows nothing of the shell's end, and holds every file the shell had open: after a crash the window's own
// processes would take the shell for alive. So it goes as its input closes, which any end of the shell does.
const MONITOR = 'gdbus monitor "$@" & read -r _; kill $!';
const SCHEME_CHANGED = /'org\.freedesktop\.appearance', 'color-scheme', <uint32 (\d)>/;
const THEME_SOURCES = { 1: "dark", 2: "light" };

let server;
let pipe;
let schemeMonitor;
// The binary's end, once the shell has asked for it.
let stopped;
// A start that came while the binary was ending, which opens the app again once it has.
let reopen = false;
// What is pending was asked about, or there is no time to ask: the window goes.
let leaving = false;
// The window's question is open.
let asking = false;
// The windows asked to close that have neither closed nor refused.
const closing = new Set();
let restarting = false;
let mainWindow;
let docsWindow;
// The notification of an AI client's write that waits, and the last request one was shown for.
let writeNotice;
let noticedWrite = "";

// fail says why the app can't go on, then ends it. Electron's showErrorBox would stop the shell while it is open, and
// with it the signal of a system that shuts down.
async function fail(message, detail) {
  void stopBinary();
  process.stderr.write(`${message}: ${detail}\n`);
  const title = app.getName();
  await dialog.showMessageBox({ type: "error", title, message, detail, buttons: ["Quit"] });
  await end(1);
}

function alive(window) {
  return window !== undefined && !window.isDestroyed();
}

// The page's own origin: dbselect://app. A WHATWG URL gives a custom scheme no origin, so it is read by its parts.
function ours(url) {
  const u = new URL(url);
  return u.protocol === `${SCHEME}:` && u.host === HOST;
}

function startServer() {
  return new Promise((resolve, reject) => {
    const recent = [];
    let answered = false;
    const timeout = setTimeout(
      () => reject(new Error(`${BINARY_NAME} did not answer.\n${recent.join("\n")}`)),
      START_TIMEOUT_MS,
    );
    server = spawn(BINARY, ["desktop"], { stdio: ["pipe", "pipe", "pipe"], windowsHide: true });
    server.on("error", (error) => {
      clearTimeout(timeout);
      reject(new Error(`${BINARY} could not be started: ${error.message}`));
    });
    server.on("exit", (code, signal) => {
      clearTimeout(timeout);
      // The system that ends a session ends the binary too.
      if (stopped || leaving) return;
      if (!answered) {
        const late = new Promise((done) => setTimeout(done, LAST_LINES_MS));
        void Promise.race([read, late]).then(() =>
          reject(new Error(whyItStopped(BINARY_NAME, code, recent))),
        );
        return;
      }
      recordExit(code, signal);
      void stoppedUnexpectedly();
    });
    const lines = createInterface({ input: server.stderr });
    lines.on("line", (line) => {
      process.stderr.write(line + "\n");
      recent.push(line);
      if (recent.length > KEPT_LOG_LINES) recent.shift();
    });
    const read = once(lines, "close");
    const connection = http2.connect(`http://${HOST}`, {
      createConnection: () => Duplex.from({ readable: server.stdout, writable: server.stdin }),
      maxSessionMemory: PIPE_MEMORY_MB,
    });
    // The binary's stdout ending means it is gone, so the session closes before the pipe reads that end. A pipe
    // half-closed under a live session throws on the session's next write, and the uncaught error's box blocks the
    // shell before it can say the binary stopped.
    server.stdout.once("end", () => connection.destroy());
    // The binary's exit says what went wrong; a broken pipe follows it.
    connection.on("error", () => {});
    pipe = connection;
    connection.ping((error) => {
      if (error) return;
      answered = true;
      clearTimeout(timeout);
      resolve();
    });
  });
}

// The reports folder beside the binary's config file: DBSELECT_CONFIG's directory, else
// the default config's, which is under Electron's appData on every OS.
function reportsDir() {
  const config = process.env.DBSELECT_CONFIG;
  return config
    ? path.join(path.dirname(path.resolve(config)), "reports")
    : path.join(app.getPath("appData"), "dbselect", "reports");
}

// The binary's next start reports this exit, unless the Go runtime wrote a crash of its own.
function recordExit(code, signal) {
  const dir = path.join(reportsDir(), "crashes");
  const record = JSON.stringify({ time: new Date().toISOString(), code, signal });
  try {
    mkdirSync(dir, { recursive: true, mode: 0o700 });
    const written = path.join(dir, `.exit-${process.pid}.json`);
    writeFileSync(written, record + "\n", { mode: 0o600 });
    renameSync(written, path.join(dir, "exit.json"));
  } catch (error) {
    process.stderr.write(`the binary's exit was not recorded: ${error.message}\n`);
  }
}

// The binary died while the app was open: the customer starts it again, on a new session, or quits.
async function stoppedUnexpectedly() {
  const options = {
    type: "error",
    buttons: ["Restart", "Quit"],
    defaultId: 0,
    cancelId: 1,
    message: "dbSelect stopped unexpectedly",
    detail: "Its crash report was kept on this machine. Restart opens dbSelect again.",
  };
  const { response } = await (alive(mainWindow)
    ? dialog.showMessageBox(mainWindow, options)
    : dialog.showMessageBox(options));
  if (response !== 0) {
    leaving = true;
    app.quit();
    return;
  }
  cookies.clear();
  try {
    await startServer();
  } catch (error) {
    await fail(NOT_STARTED, error.message);
    return;
  }
  restarting = true;
  for (const window of [mainWindow, docsWindow]) if (alive(window)) window.reload();
}

// stopBinary closes the pipe, at which the binary stops what it runs, a database's tool and its files with it, and
// ends. Killed, it would leave them.
function stopBinary() {
  stopped ??= (async () => {
    schemeMonitor?.stdin.destroy();
    if (!server?.pid || server.exitCode !== null || server.signalCode !== null) return;
    const ended = once(server, "exit");
    const late = setTimeout(() => server.kill("SIGKILL"), STOP_TIMEOUT_MS);
    pipe.destroy();
    await ended;
    clearTimeout(late);
  })();
  return stopped;
}

// end waits for the binary and leaves, unless the app was started again meanwhile.
async function end(code) {
  await stopBinary();
  if (!reopen || leaving) {
    app.exit(code);
    return;
  }
  reopen = false;
  stopped = undefined;
  asking = false;
  cookies.clear();
  await start();
}

// cookies is the window's cookie jar: the session cookie the binary sets, sent back with every request.
const cookies = new Map();

function keepCookies(setCookie) {
  for (const line of [setCookie ?? []].flat()) {
    const [pair] = line.split(";");
    const at = pair.indexOf("=");
    if (at > 0) cookies.set(pair.slice(0, at).trim(), pair.slice(at + 1).trim());
  }
}

// body is connection's response stream as the page reads it, pausing the pipe while the page is behind and cancelling
// the request when the page gives up on it. Readable.toWeb's stream does not reach the page.
function body(connection, stream) {
  // The stream still tells of data and of its end after the page gave up on the answer, and a closed controller throws at
  // either, which nothing would catch.
  let open = true;
  const last = (tell) => (value) => {
    if (open) tell(value);
    open = false;
  };
  return new ReadableStream({
    start(controller) {
      stream.on("data", (chunk) => {
        if (!open) return;
        controller.enqueue(new Uint8Array(chunk));
        if (controller.desiredSize <= 0) stream.pause();
      });
      stream.on(
        "end",
        // A binary that dies ends its answers as if they were whole.
        last(() =>
          connection.destroyed ? controller.error(new Error(CUT_OFF)) : controller.close(),
        ),
      );
      stream.on(
        "error",
        last((error) => controller.error(error)),
      );
    },
    pull() {
      stream.resume();
    },
    cancel() {
      open = false;
      stream.close(http2.constants.NGHTTP2_CANCEL);
    },
  });
}

// forward carries one of the window's requests to the binary and its answer back.
function forward(request) {
  const url = new URL(request.url);
  const headers = { ":method": request.method, ":path": url.pathname + url.search };
  for (const [name, value] of request.headers) {
    if (!HOP_BY_HOP.has(name.toLowerCase())) headers[name] = value;
  }
  if (cookies.size > 0) {
    headers.cookie = [...cookies].map(([name, value]) => `${name}=${value}`).join("; ");
  }
  const connection = pipe;
  const stream = connection.request(headers);
  // A request cut off ends its stream, which the answer's own handlers tell of.
  if (request.body) pipeline(Readable.fromWeb(request.body), stream, () => {});
  else stream.end();
  return new Promise((resolve, reject) => {
    stream.on("error", reject);
    // A session destroyed when the binary stops closes its streams with no error, and one not yet answered would wait.
    stream.on("close", () => reject(new Error(CUT_OFF)));
    stream.on("response", (answer) => {
      const status = answer[":status"];
      keepCookies(answer["set-cookie"]);
      const out = new Headers();
      for (const [name, value] of Object.entries(answer)) {
        if (name.startsWith(":") || name === "set-cookie") continue;
        for (const v of [value].flat()) out.append(name, String(v));
      }
      const empty = request.method === "HEAD" || status === 204 || status === 304;
      resolve(new Response(empty ? null : body(connection, stream), { status, headers: out }));
    });
  });
}

function setThemeSource(colorScheme) {
  nativeTheme.themeSource = THEME_SOURCES[colorScheme] ?? "system";
}

// Electron on Linux does not read the desktop's light or dark preference from the settings portal. Unread, it is dark.
function followDesktopScheme() {
  if (process.platform !== "linux") return Promise.resolve();
  schemeMonitor = spawn("sh", ["-c", MONITOR, "sh", ...PORTAL], {
    stdio: ["pipe", "pipe", "ignore"],
  });
  schemeMonitor.on("error", () => {});
  createInterface({ input: schemeMonitor.stdout }).on("line", (line) => {
    const colorScheme = SCHEME_CHANGED.exec(line)?.[1];
    if (colorScheme) setThemeSource(colorScheme);
  });
  const read = [
    "call",
    ...PORTAL,
    "--timeout",
    "2",
    "--method",
    "org.freedesktop.portal.Settings.Read",
    "org.freedesktop.appearance",
    "color-scheme",
  ];
  return new Promise((resolve) => {
    execFile("gdbus", read, { timeout: 2000 }, (error, stdout) => {
      if (error) nativeTheme.themeSource = "dark";
      else setThemeSource(/uint32 (\d)/.exec(stdout)?.[1]);
      resolve();
    });
  });
}

// The window reaches the binary through the pipe alone, so it sends nothing to the network. Of what a page may ask of
// the machine it gets one thing, to copy: a camera, a microphone, or a place is nothing a database client needs.
function stayOffline() {
  session.defaultSession.setSpellCheckerEnabled(false);
  session.defaultSession.setPermissionCheckHandler((_page, permission) => permission === COPY);
  session.defaultSession.setPermissionRequestHandler((_page, permission, respond) =>
    respond(permission === COPY),
  );
  session.defaultSession.webRequest.onBeforeRequest((details, respond) => {
    respond({ cancel: /^(https?|wss?):$/.test(new URL(details.url).protocol) });
  });
}

// A file's extension as the page gives it for a save: a dot, then letters, digits, and dots, as ".sql.gz".
const EXTENSION = /^\.[A-Za-z0-9]+(\.[A-Za-z0-9]+)*$/;

// The page asks for a path through the preload script. answer handles a channel for the server's own page alone,
// giving handler the window that asked, and answers any other frame null.
function answer(channel, handler) {
  ipcMain.handle(channel, (event, ...args) =>
    event.senderFrame && ours(event.senderFrame.url)
      ? handler(BrowserWindow.fromWebContents(event.sender), ...args)
      : null,
  );
}

// The kind the page names, when it is one of kinds' own.
function kindOf(kinds, kind) {
  return Object.hasOwn(kinds, kind) ? kinds[kind] : undefined;
}

// Files the system asked the app to open, kept until the page says that it takes them.
let asked = [];
let takesFiles = false;

function openFiles(paths) {
  if (paths.length === 0) return;
  if (takesFiles && alive(mainWindow)) {
    mainWindow.webContents.send("open-files", paths);
  } else {
    asked.push(...paths);
  }
}

// The files a command line names, as the system's Open with starts the app.
function filesOf(argv, cwd) {
  return argv
    .slice(1)
    .filter((arg) => arg !== "" && !arg.startsWith("-"))
    .map((arg) => fileOf(arg, cwd))
    .filter((file) => file !== null);
}

// A URL that names another host, or a folder that can't be read, is no file to open and no reason to stop.
function fileOf(arg, cwd) {
  try {
    const file = arg.startsWith("file://") ? fileURLToPath(arg) : path.resolve(cwd, arg);
    return statSync(file).isFile() ? file : null;
  } catch {
    return null;
  }
}

function answerFileDialog() {
  ipcMain.on("takes-files", (event) => {
    if (!event.senderFrame || !ours(event.senderFrame.url)) return;
    takesFiles = true;
    openFiles(asked.splice(0));
  });
  answer("pick-file", async (window, kind) => {
    const asked = kindOf(fileKinds, kind);
    if (!asked) return null;
    const { canceled, filePaths } = await dialog.showOpenDialog(window, {
      title: asked.title,
      properties: ["openFile"],
      filters: [asked.filter, { name: "All files", extensions: ["*"] }],
    });
    return canceled ? null : (filePaths[0] ?? null);
  });
  answer("pick-data-files", async (window) => {
    const { title, filter } = fileKinds.data;
    const { canceled, filePaths } = await dialog.showOpenDialog(window, {
      title,
      properties: ["openFile", "multiSelections"],
      filters: [filter, { name: "All files", extensions: ["*"] }],
    });
    return canceled ? [] : filePaths;
  });
  // A file to write: the OS's dialog names it and asks before it replaces one. The page gives the name to start
  // from, of which only its last part is taken, and the extension of the files to show.
  answer("pick-save-file", async (window, kind, defaultName, extension) => {
    const asked = kindOf(saveKinds, kind);
    if (!asked) return null;
    const shown =
      typeof extension === "string" && EXTENSION.test(extension)
        ? [{ name: asked.files, extensions: [extension.slice(1)] }]
        : [];
    const { canceled, filePath } = await dialog.showSaveDialog(window, {
      title: asked.title,
      defaultPath: typeof defaultName === "string" ? path.basename(defaultName) : undefined,
      filters: [...shown, { name: "All files", extensions: ["*"] }],
      properties: ["createDirectory", "showOverwriteConfirmation"],
    });
    return canceled ? null : filePath || null;
  });
  answer("pick-folder", async (window) => {
    const { canceled, filePaths } = await dialog.showOpenDialog(window, {
      title: "Choose a folder",
      properties: ["openDirectory", "createDirectory"],
    });
    return canceled ? null : (filePaths[0] ?? null);
  });
}

function dropWriteNotice() {
  writeNotice?.close();
  writeNotice = undefined;
}

function raise(window) {
  if (window.isMinimized()) window.restore();
  window.show();
  window.focus();
}

// The page says how many writes of AI clients wait to be approved, and the newest. Behind other windows the shell
// tells of each one once, by its connection's name alone: a notification may show on a locked screen, so neither the
// SQL nor a host is ever in it. Clicking it opens the request, and approves nothing.
function answerWaitingWrites() {
  answer("ai-writes-wait", (window, count, id, connection) => {
    const waits = Number.isInteger(count) && count > 0;
    app.setBadgeCount(waits ? count : 0);
    if (!waits) {
      dropWriteNotice();
      window.flashFrame(false);
      return;
    }
    if (window.isFocused() || id === noticedWrite) return;
    noticedWrite = id;
    window.flashFrame(true);
    if (!Notification.isSupported()) return;
    dropWriteNotice();
    writeNotice = new Notification({
      title: `An AI client asks to write on ${String(connection).slice(0, 80)}`,
      body: "Nothing has run. Open dbSelect to approve or refuse.",
      icon: ICON,
    });
    writeNotice.on("click", () => {
      raise(window);
      window.webContents.send("review-ai-writes", id);
    });
    writeNotice.show();
  });
}

// A window stays on the app, and opens no other but the docs, in a window of their own. A link to the site
// opens in the system's browser, never in a window of the app.
function guard(window) {
  window.setMenuBarVisibility(false);
  window.webContents.setWindowOpenHandler(({ url }) => {
    const target = new URL(url);
    if (ours(url) && /^\/docs(\/|$)/.test(target.pathname)) openDocs(target);
    else if (target.origin === SITE_ORIGIN) void shell.openExternal(url);
    return { action: "deny" };
  });
  window.webContents.on("will-navigate", (event, target) => {
    if (!ours(target)) event.preventDefault();
  });
  window.on("close", () => closing.add(window));
  window.once("closed", () => closing.delete(window));
  // Chromium drops a close when a page that was already on its way in takes the place of the one it asked.
  const closeAgain = () => closing.has(window) && window.close();
  window.webContents.on("did-navigate", closeAgain);
  window.webContents.on("did-fail-load", closeAgain);
}

// The docs open beside the app, so a workspace keeps its tabs, results, and pending changes. One window serves
// every page of them.
function openDocs(url) {
  if (alive(docsWindow)) {
    void docsWindow.loadURL(url.href);
    docsWindow.focus();
    return;
  }
  docsWindow = new BrowserWindow({
    width: 1280,
    height: 900,
    icon: ICON,
    webPreferences: { contextIsolation: true, sandbox: true },
  });
  guard(docsWindow);
  const window = docsWindow;
  window.webContents.on("render-process-gone", () => window.destroy());
  void docsWindow.loadURL(url.href);
}

function openWindow() {
  const window = new BrowserWindow({
    width: 1440,
    height: 900,
    icon: ICON,
    show: false,
    webPreferences: {
      contextIsolation: true,
      sandbox: true,
      preload: path.join(import.meta.dirname, "preload.cjs"),
    },
  });
  window.once("ready-to-show", () => window.show());
  window.webContents.on("did-start-navigation", (details) => {
    if (details.isMainFrame && !details.isSameDocument) takesFiles = false;
  });
  // A restart's reload is over: the next unload asks again.
  window.webContents.on("did-finish-load", () => {
    restarting = false;
  });
  // The docs' window does not keep the app open: closing this one quits, and the binary stops.
  window.once("closed", () => app.quit());
  window.on("focus", () => {
    window.flashFrame(false);
    dropWriteNotice();
  });
  guard(window);
  mainWindow = window;
  // Windows ends the session soon after, whatever is open.
  window.on("session-end", () => (leaving = true));
  // A page with work that would go with it refuses to unload. A browser asks; Electron keeps the window open and
  // says nothing, so the shell asks, on a quit too: the binary runs until the window is gone.
  window.webContents.on("will-prevent-unload", (event) => {
    if (leaving || restarting) event.preventDefault();
    else void askToLeave(window);
  });
  window.webContents.on("render-process-gone", (_event, { reason }) => {
    if (reason !== "clean-exit" && !leaving && !restarting) void pageStopped(window);
  });
  window.on("unresponsive", () => void pageHangs(window));
  void window.loadURL(`${ORIGIN}/`);
}

// The page's own process died, which leaves the window blank, and the binary runs on.
async function pageStopped(window) {
  const { response } = await dialog.showMessageBox(window, {
    type: "error",
    buttons: ["Reload", "Quit"],
    defaultId: 0,
    cancelId: 1,
    message: "dbSelect's window stopped unexpectedly",
    detail: "Pending changes are lost. Open transactions stay open.",
  });
  if (window.isDestroyed()) return;
  closing.delete(window);
  if (response === 0) window.reload();
  else window.destroy();
}

// A page that hangs is asked nothing: Electron neither closes nor reloads its window before the page has agreed.
async function pageHangs(window) {
  if (asking || leaving) return;
  asking = true;
  const answers = new AbortController();
  const goesOn = () => answers.abort();
  window.once("responsive", goesOn);
  const { response } = await dialog.showMessageBox(window, {
    type: "warning",
    buttons: ["Wait", "Reload", "Quit"],
    defaultId: 0,
    cancelId: 0,
    message: "dbSelect's window is not responding",
    detail: "Reload or Quit loses pending changes. Open transactions stay open on Reload.",
    signal: answers.signal,
  });
  asking = false;
  if (window.isDestroyed()) return;
  closing.delete(window);
  window.off("responsive", goesOn);
  if (response === 1) {
    restarting = true;
    window.webContents.forcefullyCrashRenderer();
    window.webContents.reload();
  } else if (response === 2) {
    window.destroy();
  }
}

// askToLeave asks once, however often the window is closed meanwhile. It leaves the shell running, which a box that
// waits in place would stop, a shutdown's signal with it.
async function askToLeave(window) {
  if (asking) return;
  asking = true;
  const closes = closing.has(window);
  const { response } = await dialog.showMessageBox(window, {
    type: "question",
    defaultId: 1,
    cancelId: 1,
    ...(closes
      ? {
          buttons: ["Leave", "Stay"],
          message: "Leave without committing?",
          detail:
            "What is not committed or saved will be lost: pending changes, open transactions, and work still running.",
        }
      : {
          buttons: ["Reload", "Stay"],
          message: "Reload without committing?",
          detail:
            "Pending changes will be lost, and work still running stops. Open transactions stay open.",
        }),
  });
  asking = false;
  closing.delete(window);
  if (response !== 0 || window.isDestroyed()) return;
  if (closes) {
    // A second close is dropped while the page still hears that the first was refused.
    window.destroy();
  } else {
    restarting = true;
    window.reload();
  }
}

// leave quits with no question, and with one open that nobody answers.
function leave() {
  leaving = true;
  app.quit();
  setTimeout(() => void end(0), LEAVE_MS);
}

// start opens the app: the binary, then its window.
async function start() {
  try {
    await Promise.all([startServer(), followDesktopScheme()]);
  } catch (error) {
    await fail(NOT_STARTED, error.message);
    return;
  }
  openWindow();
}

// unwritable is why the shell's own folder can't be used, if it can't: Electron says nothing of it, and takes it for
// another dbSelect that is open.
function unwritable() {
  const folder = app.getPath("userData");
  try {
    mkdirSync(folder, { recursive: true, mode: 0o700 });
    accessSync(folder, constants.R_OK | constants.W_OK | constants.X_OK);
  } catch (error) {
    return `dbSelect keeps its files in ${folder}, and can't write there: ${error.message}`;
  }
}

// A standard, secure scheme gives the page an origin of its own, storage, and fetch with streamed answers.
protocol.registerSchemesAsPrivileged([
  {
    scheme: SCHEME,
    privileges: {
      standard: true,
      secure: true,
      supportFetchAPI: true,
      stream: true,
      corsEnabled: true,
    },
  },
]);

// Beside the binary's default config file, not in Electron's default, named for productName.
app.setPath("userData", path.join(app.getPath("appData"), "dbselect", "desktop"));

// Windows shows a notification only of an app it knows by the ID its shortcut was installed under.
if (process.platform === "win32") app.setAppUserModelId("app.dbselect.desktop");

// A Flatpak's desktop file is named for its ID, which the window's app ID and WM_CLASS must match.
if (process.env.FLATPAK_ID) app.setDesktopName(`${process.env.FLATPAK_ID}.desktop`);

// Started from a terminal that has closed, the shell logs to nobody, which is no error.
for (const output of [process.stdout, process.stderr]) output.on("error", () => {});

// Node loads what fetch is made of at its first use. Loaded here, it is whole before a debugger, such as the specs',
// can break in on it: half loaded, it would answer no request, and leave the window empty.
void Headers;

const closed = unwritable();
if (closed) {
  void app.whenReady().then(() => fail(NOT_STARTED, closed));
} else if (!app.requestSingleInstanceLock()) {
  app.quit();
} else {
  app.on("second-instance", (_event, argv, cwd) => {
    openFiles(filesOf(argv, cwd));
    if (alive(mainWindow)) {
      if (mainWindow.isMinimized()) mainWindow.restore();
      mainWindow.focus();
    } else if (stopped) {
      reopen = true;
    }
  });
  // macOS names each file by an event, which can come before the app is ready.
  app.on("open-file", (event, file) => {
    event.preventDefault();
    openFiles([file]);
  });
  asked.push(...filesOf(process.argv, process.cwd()));
  app.on("window-all-closed", () => app.quit());
  // The binary stops once the windows are gone: until then a quit can still be refused, to commit what is pending. The
  // shell outlives it, as Windows ends a process' children with it.
  app.on("will-quit", (event) => {
    event.preventDefault();
    void end(0);
  });
  Menu.setApplicationMenu(
    Menu.buildFromTemplate([
      ...(process.platform === "darwin" ? [{ role: "appMenu" }] : []),
      { role: "fileMenu" },
      { role: "editMenu" },
      { role: "viewMenu" },
      { role: "windowMenu" },
    ]),
  );
  void app.whenReady().then(() => {
    protocol.handle(SCHEME, forward);
    stayOffline();
    answerFileDialog();
    answerWaitingWrites();
    // A question nobody answers would hold up the machine's shutdown. Electron takes the signals for its own when it is
    // ready, so they are taken back after.
    powerMonitor.on("shutdown", () => {
      leaving = true;
      setTimeout(() => (leaving = false), SHUTDOWN_MS);
    });
    for (const signal of ["SIGHUP", "SIGINT", "SIGTERM"]) process.on(signal, leave);
    return start();
  });
}
