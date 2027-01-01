// What a module of shots is written with: the Shot it exports, the stage its scene drives the app through, and the
// capture taken once the scene is set. The places of the app it reaches are the e2e specs' own (../tests/screens.ts).
import type { Browser, Locator, Page } from "@playwright/test";
import {
  connectSaved,
  openSchema,
  openTable,
  runQuery,
  settled as arrived,
  sidebarView,
} from "../tests/screens.ts";
import type { App } from "./app.ts";
import type { Config, ConnectionName } from "./config.ts";

export type Scheme = "light" | "dark";

export type Rect = { x: number; y: number; width: number; height: number };

// The whole pixels nearest a rectangle's edges: a box centred in the window can sit on a fraction of a pixel, and
// a clip rounded outward from it takes in a line of what is behind it.
export function rectOf(left: number, top: number, right: number, bottom: number): Rect {
  const x = Math.max(0, Math.round(left));
  const y = Math.max(0, Math.round(top));
  return { x, y, width: Math.round(right) - x, height: Math.round(bottom) - y };
}

// An element's box once two looks in a row agree: a fold or a dialog opens by an animation in its shadow root,
// which settled() does not see.
export async function settledBox(part: Locator) {
  let last = "";
  for (let attempt = 0; attempt < 40; attempt++) {
    const box = await part.boundingBox();
    if (box && JSON.stringify(box) === last) return box;
    last = JSON.stringify(box);
    await part.page().waitForTimeout(100);
  }
  throw new Error(`${part} never stopped moving`);
}

// The open dialog's own box, in the wa-dialog's shadow root: the wa-dialog itself covers the window. A dialog is
// clipped to it with no margin, its border the edge, since around it is only the page behind, cut off.
export function dialogBox(page: Page) {
  return page.locator("wa-dialog[open] [part~='dialog']");
}

// The same of the dialog with that title, where it opened over another.
export function dialogNamed(page: Page, title: string) {
  return page.locator(`wa-dialog[open][label="${title}"] [part~='dialog']`);
}

// What takes the keyboard lets go of it, so no ring or caret is drawn where the last choice was made.
export function unfocus(page: Page) {
  return page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
}

// A pin is where on its picture an element's box has its top-left corner, in percent of the picture's width and
// height: a pin drawn there marks the element and leaves its label in sight.
export type Pins = Record<string, [number, number]>;

export type Shot = {
  name: string;
  viewport: { width: number; height: number };
  clip?: Rect | ((page: Page) => Locator);
  margin?: number;
  keepPointer?: boolean;
  // The elements a page numbers on the picture, each by a kebab-case name.
  pins?: Record<string, (page: Page) => Locator>;
  // The compose engines the scene opens beside the demo's PostgreSQL, MongoDB, and Redis, by dev/db.sh's names.
  engines?: string[];
  // A change to the config file the instance starts on: no license chosen, the reporting screen not answered.
  config?: (config: Config) => Config;
  // The MCP server's port, where a screen prints its address: the AI clients page marks any but 7432 custom.
  mcpPort?: number;
  // The database tools the instance finds installed, by their names in dev/tools: each a shim run from its server's
  // image, found in /usr/local/bin. It needs bubblewrap (bwrap).
  installed?: string[];
  // The instance's directory is its HOME, /home/dana, for a screen that prints a file's full path. It needs bwrap too.
  home?: boolean;
  // The page watches for the writes AI clients ask for, by a request that stays open.
  watching?: boolean;
  scene: (stage: Stage) => Promise<void>;
  // Takes back what the scene made outside its instance's own directory, a server's database or jobs, whether or not
  // the picture was taken.
  after?: () => Promise<void>;
};

export type Stage = ReturnType<typeof stageOf>;

export const SCALE = 2;

// The demo's last day, at a standstill: a screen that prints the time, as a chart's "ran" does, prints this one.
const NOW = new Date("2026-10-31T16:20:00Z");

function stageOf(page: Page, app: App, watching?: boolean) {
  const tabs = page.getByRole("navigation", { name: "Open tabs" });
  const pane = page.locator(".query-pane");
  const editor = pane.getByRole("textbox", { name: /editor$/ });

  async function settled() {
    await arrived(page, watching);
    await page.evaluate(() => document.fonts.ready);
  }

  // Everything in the query tab run, or what it holds replaced by sql and run, until its outcome shows.
  async function run(sql?: string) {
    await pane
      .locator(".query-outcome")
      .evaluateAll((earlier) => earlier.forEach((el) => el.setAttribute("data-earlier", "")));
    if (sql === undefined) {
      await editor.focus();
      await page.keyboard.press("ControlOrMeta+Shift+Enter");
    } else {
      await runQuery(page, sql);
    }
    await pane.locator(".query-outcome:not([data-earlier])").waitFor();
    await settled();
  }

  async function expand(schema: string) {
    const item = await openSchema(page, schema);
    await item.locator("wa-tree-item").first().waitFor();
    return item;
  }

  return {
    page,
    app,
    settled,
    run,
    expand,
    mcp: app.mcp,

    async workspace(connection: ConnectionName | (string & {}), ...schemas: string[]) {
      await connectSaved(page, connection);
      for (const schema of schemas) await expand(schema);
    },

    async table(schema: string, name: string) {
      await openTable(page, schema, name);
      await page.getByRole("gridcell").first().waitFor();
    },

    async query(text: string, runs = true) {
      const empty = editor.locator(".cm-placeholder");
      if (!(await editor.isVisible())) {
        await tabs
          .getByRole("link", { name: /Query \d+/ })
          .last()
          .click();
        await editor.waitFor();
      }
      if (!(await empty.isVisible())) {
        await tabs.getByRole("button", { name: "New query" }).click();
        await empty.waitFor();
      }
      await editor.click();
      await page.keyboard.insertText(text);
      if (runs) await run();
    },

    sidebar(view: "Database" | "Saved") {
      return sidebarView(page, view);
    },
  };
}

async function clipOf(page: Page, shot: Shot): Promise<Rect | undefined> {
  if (typeof shot.clip !== "function") return shot.clip;
  const box = await settledBox(shot.clip(page));
  const margin = shot.margin ?? 0;
  return rectOf(
    box.x - margin,
    box.y - margin,
    Math.min(shot.viewport.width, box.x + box.width + margin),
    Math.min(shot.viewport.height, box.y + box.height + margin),
  );
}

async function pinsOf(page: Page, shot: Shot, clip: Rect | undefined): Promise<Pins | undefined> {
  if (!shot.pins) return undefined;
  const frame = clip ?? { x: 0, y: 0, ...page.viewportSize()! };
  const pins: Pins = {};
  for (const [name, find] of Object.entries(shot.pins)) {
    const box = await find(page).boundingBox();
    if (!box) throw new Error(`nothing is drawn for its pin ${name}`);
    const x = ((box.x - frame.x) / frame.width) * 100;
    const y = ((box.y - frame.y) / frame.height) * 100;
    if (x < 0 || x > 100 || y < 0 || y > 100) {
      throw new Error(`its pin ${name} is outside the picture, at ${x}%, ${y}%`);
    }
    pins[name] = [Math.round(x * 10) / 10, Math.round(y * 10) / 10];
  }
  return pins;
}

function gridCuts(page: Page): Promise<string> {
  return page.evaluate(() => {
    const table = [...document.querySelectorAll("wa-data-grid")]
      .find((grid) => grid.checkVisibility())
      ?.shadowRoot?.querySelector("[part~='table']");
    if (!table) return "";
    const edge = table.getBoundingClientRect();
    const cut = (part: string, what: string, from: "top" | "left", to: "bottom" | "right") =>
      [...table.querySelectorAll(`[part~='${part}']`)]
        .map((el) => el.getBoundingClientRect())
        .filter((box) => box[from] < edge[to] - 1 && box[to] > edge[to] + 1)
        .slice(0, 1)
        .map(
          (box) =>
            `${Math.round(edge[to] - box[from])}px into a ${what}, ${Math.round(box[to] - edge[to])}px short of its end`,
        );
    return [
      ...cut("row", "row", "top", "bottom"),
      ...cut("header-cell", "column", "left", "right"),
    ].join("; ");
  });
}

export async function capture(
  browser: Browser,
  app: App,
  shot: Shot,
  scheme: Scheme,
  failed: string,
): Promise<{ png: Buffer; pins?: Pins }> {
  const context = await browser.newContext({
    baseURL: app.url,
    viewport: shot.viewport,
    deviceScaleFactor: SCALE,
    colorScheme: scheme,
    reducedMotion: "reduce",
    locale: "en-US",
    timezoneId: "UTC",
  });
  context.setDefaultTimeout(15_000);
  const page = await context.newPage();
  page.on("pageerror", (error) =>
    console.warn(`${shot.name} (${scheme}): the page threw ${error}`),
  );
  try {
    await page.clock.setFixedTime(NOW);
    const stage = stageOf(page, app, shot.watching);
    await shot.scene(stage);
    if (!shot.keepPointer) await page.mouse.move(0, 0);
    await stage.settled();
    const clip = await clipOf(page, shot);
    const pins = await pinsOf(page, shot, clip);
    const cuts = clip ? "" : await gridCuts(page);
    if (cuts) console.warn(`${shot.name} (${scheme}): its grid ends ${cuts}`);
    let last: Buffer | undefined;
    for (let attempt = 0; attempt < 40; attempt++) {
      const png = await page.screenshot({ animations: "disabled", clip });
      if (last && png.equals(last)) return { png, pins };
      last = png;
      await page.waitForTimeout(250);
    }
    throw new Error("the window never stopped changing");
  } catch (cause) {
    await page.screenshot({ path: failed }).catch(() => undefined);
    throw new Error(`${shot.name} (${scheme}) failed; the window as it stood is ${failed}`, {
      cause,
    });
  } finally {
    await context.close();
  }
}
