// The SQL editor's shots, on acme-prod: a plan as a tree, completion from the schema, a transaction held by a tab,
// a saved query's result, and the server's activity; then the docs' own: a query tab with its parts numbered, a
// failed statement, the history, and the landing's plan, transaction, activity, and saved query framed for a docs
// page.
import type { Locator, Page } from "@playwright/test";
import pg from "pg";
import { serverActivity, toast } from "../tests/screens.ts";
import { split as fit } from "./charts.ts";
import { POSTGRES } from "./demo.ts";
import { type Rect, rectOf, settledBox, type Shot, type Stage, unfocus } from "./stage.ts";

// Whatever was typed into last keeps the focus, and its ring and caret with it.
// A close-up framed by a rectangle its scene measures, where no one element's box is the frame: the scene answers
// how to measure it, which is done again until two looks in a row agree, since a fold opens by an animation in its
// shadow root, which settled() does not see.
function framed(
  name: string,
  viewport: Shot["viewport"],
  scene: (stage: Stage) => Promise<() => Promise<Rect>>,
  keepPointer = false,
): Shot {
  const shot: Shot = {
    name,
    viewport,
    keepPointer,
    scene: async (stage) => {
      const measure = await scene(stage);
      await stage.settled();
      let last = "";
      for (let attempt = 0; attempt < 40; attempt++) {
        shot.clip = await measure();
        if (JSON.stringify(shot.clip) === last) return;
        last = JSON.stringify(shot.clip);
        await stage.page.waitForTimeout(150);
      }
      throw new Error(`${name}: its parts never stopped moving`);
    },
  };
  return shot;
}

// A close-up of parts that share no box of their own: the rectangle around them, this far out from them.
export function closeUp(
  name: string,
  viewport: Shot["viewport"],
  margin: number,
  scene: (stage: Stage) => Promise<Locator[]>,
  keepPointer = false,
): Shot {
  const around = async (parts: Locator[]) => {
    const boxes = [];
    for (const part of parts) {
      const box = await part.boundingBox();
      if (!box) throw new Error(`${name}: nothing is drawn for ${part}`);
      boxes.push(box);
    }
    return rectOf(
      Math.min(...boxes.map((b) => b.x)) - margin,
      Math.min(...boxes.map((b) => b.y)) - margin,
      Math.min(viewport.width, Math.max(...boxes.map((b) => b.x + b.width)) + margin),
      Math.min(viewport.height, Math.max(...boxes.map((b) => b.y + b.height)) + margin),
    );
  };
  return framed(
    name,
    viewport,
    async (stage) => {
      const parts = await scene(stage);
      return () => around(parts);
    },
    keepPointer,
  );
}

const tabs = (page: Page) => page.getByRole("navigation", { name: "Open tabs" });

// The sidebar put away, so the tabs have the window's width.
const sidebarAway = (page: Page) => page.locator("#sidebar-toggle").click();
const toolbar = (page: Page) => page.locator(".query-toolbar");

// Drags the divider between the editor and the results until the editor is this tall. Every open query tab's split
// is drawn, so it is the one in sight.
async function split(page: Page, height: number) {
  const panel = page.locator("wa-split-panel.query-split:visible");
  const frame = await settledBox(panel);
  const divider = await settledBox(panel.locator("[part~='divider']"));
  const x = divider.x + divider.width / 2;
  await page.mouse.move(x, divider.y + divider.height / 2);
  await page.mouse.down();
  await page.mouse.move(x, frame.y + height + divider.height / 2, { steps: 5 });
  await page.mouse.up();
  // Left on the divider, the pointer keeps it lit.
  await page.mouse.move(x, frame.y + height / 2);
}

// The accounts that owe the most on a subscription that is past due. Overdue invoices are nearly all of past-due
// subscriptions, which the planner cannot know: it expects 6 rows from the join and gets 105.
const OWED = `SELECT a.name AS account, count(*) AS invoices, sum(i.amount_cents) / 100.0 AS owed
FROM billing.invoices i
JOIN billing.subscriptions s ON s.id = i.subscription_id
JOIN app.accounts a ON a.id = i.account_id
WHERE i.status = 'overdue' AND s.status = 'past_due'
GROUP BY a.id
ORDER BY owed DESC;`;

// A statement half written: the alias i is billing.invoices, so its nine columns are what is offered.
const TYPING = `SELECT a.name, i.number, i.amount_cents, i.due_at
FROM billing.invoices i
JOIN app.accounts a ON a.id = i.account_id
WHERE i.status = 'overdue'
  AND `;

// Kinlochan Coffee's eleven monitors are none of them paused, so this changes no value even if it were committed.
// No scene commits it: the tab's connection ends with the instance, which rolls it back.
const RESUME = `BEGIN;

UPDATE app.monitors
SET paused = false
WHERE account_id = (SELECT id FROM app.accounts WHERE slug = 'kinlochan-coffee');`;

// The same statement with its subquery on a line of its own, so that every line ends inside a close-up's width.
const RESUME_NARROW = `BEGIN;

UPDATE app.monitors
SET paused = false
WHERE account_id = (SELECT id FROM app.accounts
                    WHERE slug = 'kinlochan-coffee');`;

// The sessions the activity shot lists: Acme's services at work on one invoice, Farholt Books' overdue one. They
// run from here, as the role the app signs in as, and none of them commits.
const INVOICE = 11201;

// A report that keeps one backend busy for most of two minutes, five times what its scene takes: for each invoice,
// three times over, every payment made before each earlier invoice of its account.
const REPORT = `SELECT a.name, i.number, i.amount_cents,
       (SELECT sum(p.amount_cents)
        FROM billing.invoices e JOIN billing.payments p ON p.processed_at <= e.issued_at
        WHERE e.account_id = i.account_id AND e.issued_at <= i.issued_at AND p.status = 'succeeded') AS collected,
       (SELECT count(*)
        FROM billing.invoices e JOIN billing.payments p ON p.processed_at <= e.issued_at
        WHERE e.account_id = i.account_id AND e.issued_at <= i.issued_at) AS payments,
       (SELECT max(p.processed_at)
        FROM billing.invoices e JOIN billing.payments p ON p.processed_at <= e.issued_at
        WHERE e.account_id = i.account_id AND e.issued_at <= i.issued_at) AS last_payment
FROM billing.invoices i
JOIN app.accounts a ON a.id = i.account_id
ORDER BY i.issued_at`;

// How long the report and the blocked UPDATE have run in the picture, in milliseconds: each past ten seconds,
// where the view prints tenths, and mid-tenth, so the few milliseconds a start takes move neither.
const REPORT_RAN = 19_240;
const BLOCKED_RAN = 11_240;

type Session = { client: pg.Client; pid: number };

async function session(application: string): Promise<Session> {
  const client = new pg.Client({
    host: POSTGRES.host,
    port: POSTGRES.port,
    database: POSTGRES.database,
    user: POSTGRES.username,
    password: POSTGRES.password,
    application_name: application,
  });
  // A session ended from another one says so here; nothing waits on it.
  client.on("error", () => undefined);
  await client.connect();
  const { rows } = await client.query<{ pid: number }>("SELECT pg_backend_pid() AS pid");
  return { client, pid: rows[0]!.pid };
}

// Ends the sessions from one more, since a backend at work does not see that its client has gone: the report would
// run on to its timeout.
async function end(held: Session[]) {
  try {
    const { client: control } = await session("psql");
    for (const { pid } of held) await control.query("SELECT pg_terminate_backend($1)", [pid]);
    await control.end();
  } finally {
    await Promise.all(held.map(({ client }) => client.end().catch(() => undefined)));
  }
}

// The last activity shot's sessions, still closing when the next begins: it waits, since it locks the same invoice.
let closing: Promise<void> = Promise.resolve();

// Opens the sessions and answers when the report began, by the server's clock. They are closed when the page is,
// not when the scene ends: the capture is taken after the scene, and the view reads the list again every 5 seconds.
async function sessions(page: Page): Promise<number> {
  await closing;
  const held: Session[] = [];
  const open = async (application: string) => {
    const opened = await session(application);
    held.push(opened);
    return opened;
  };
  page.once("close", () => {
    closing = end(held).catch((failure) =>
      console.warn("editor-activity: its sessions did not end", failure),
    );
  });

  // The blocked UPDATE is opened first, so it is ended first and never gets the lock it waits for. It is in a
  // transaction of its own besides: had it the lock, its change would still be rolled back with its session.
  const blocked = await open("acme-api");
  const report = await open("reports");
  const worker = await open("billing-worker");
  const api = await open("acme-api");
  const counter = await open("billing-worker");

  await api.client.query(
    "SELECT number, amount_cents, status, due_at FROM billing.invoices WHERE account_id = $1 ORDER BY issued_at DESC LIMIT 20",
    [798],
  );
  await counter.client.query("SELECT count(*) FROM billing.invoices WHERE status = 'overdue'");
  await worker.client.query("BEGIN");
  await worker.client.query(`SELECT * FROM billing.invoices WHERE id = ${INVOICE} FOR UPDATE`);

  // One backend and no parallel workers, each of which the view would list; and an end, should this process die
  // before it ends the session.
  await report.client.query("SET max_parallel_workers_per_gather = 0");
  await report.client.query("SET statement_timeout = '120s'");
  report.client.query(REPORT).catch(() => undefined);
  await new Promise((resolve) => setTimeout(resolve, REPORT_RAN - BLOCKED_RAN));
  await blocked.client.query("BEGIN");
  blocked.client
    .query(`UPDATE billing.invoices SET status = 'paid', paid_at = now() WHERE id = ${INVOICE}`)
    .catch(() => undefined);

  const { client: clock } = await session("psql");
  const { rows } = await clock.query<{ started: Date }>(
    "SELECT query_start AS started FROM pg_stat_activity WHERE pid = $1",
    [report.pid],
  );
  await clock.end();
  return rows[0]!.started.getTime();
}

// Explain analyze of the overdue accounts.
async function plan(stage: Stage, sidebar: boolean) {
  const { page } = stage;
  // A node lists the blocks it read from disk only while the server's cache is cold, which makes the first
  // scheme's tree taller than the second's: the statement is run once first, so both find the cache warm.
  await stage.mcp("query", { connection: "acme-prod", sql: OWED });
  await stage.workspace("acme-prod", "app", "billing");
  if (!sidebar) await sidebarAway(page);
  await stage.query(OWED, false);
  await split(page, 173);
  await toolbar(page).getByRole("button", { name: "Explain" }).click();
  await page.getByRole("menuitem", { name: "Explain analyze" }).click();
  await page.getByText(/execution [\d.]+ ms/).waitFor();
  await unfocus(page);
}

// Kinlochan Coffee's monitors resumed in a transaction the tab holds open, the UPDATE's result shown.
async function transaction(stage: Stage, sql: string, sidebar: boolean) {
  const { page } = stage;
  await stage.workspace("acme-prod");
  if (!sidebar) await sidebarAway(page);
  await stage.query(sql, false);
  await split(page, 140);
  await resume(stage);
}

// The tab's statements run, and the UPDATE's result shown.
async function resume(stage: Stage) {
  const { page } = stage;
  await stage.run();
  await toolbar(page).getByText("Transaction open").waitFor();
  await page.getByRole("tab", { name: /UPDATE 11/ }).click();
  await page.getByText("11 rows affected").waitFor();
  await unfocus(page);
}

// The Saved view, and the slowest monitors' saved query run in its own tab.
async function savedQuery(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod");
  await stage.sidebar("Saved");
  await page.getByRole("link", { name: "Slowest monitors this week" }).click();
  await page
    .locator(".query-pane")
    .getByRole("textbox", { name: /editor$/ })
    .waitFor();
  await split(page, 236);
  await stage.run();
  await unfocus(page);
}

// The server's sessions at work on one invoice, filtered to it, with the sidebar put away. The head says when the
// sessions were read: readNow, at the moment they were; else at the demo's last moment, where the window's clock
// stands, so that the head is the same every run.
async function activity(stage: Stage, readNow: boolean) {
  const { page } = stage;
  await stage.workspace("acme-prod");
  // The sessions' table wants the whole window: beside the sidebar its State column is narrower than a chip.
  await sidebarAway(page);
  const started = await sessions(page);
  // The view times a statement by the server's clock as it read the sessions, which the harness cannot stop: it
  // opens once the report has run this long, so the report shows that or a little more.
  const wait = started + REPORT_RAN - Date.now();
  if (wait > 0) await page.waitForTimeout(wait);
  if (readNow) await page.clock.setFixedTime(new Date(started + REPORT_RAN));
  await serverActivity(page);
  await page.getByRole("searchbox", { name: "Filter the sessions" }).fill("invoices");
  // The report still runs and the UPDATE still waits, or the picture is another one.
  const listed = page.getByRole("table", { name: "Server activity" });
  await listed
    .getByRole("row")
    .filter({ hasText: "reports" })
    .getByText(/^\d+\.\d s$/)
    .waitFor();
  await listed.getByText("Lock: transactionid", { exact: true }).waitFor();
  await listed.getByText("idle in transaction", { exact: true }).waitFor();
  await unfocus(page);
}

// The overdue invoices, oldest due first, with each one's account and plan: the docs' query tab.
const OVERDUE = `SELECT i.number, a.name AS account, p.name AS plan,
       round(i.amount_cents / 100.0, 2) AS amount, i.due_at::date AS due
FROM billing.invoices i
JOIN app.accounts a ON a.id = i.account_id
JOIN billing.subscriptions s ON s.id = i.subscription_id
JOIN billing.plans p ON p.id = s.plan_id
WHERE i.status = 'overdue'
ORDER BY i.due_at;`;

// A typo in a column's name, on the statement's third line: PostgreSQL says where, and hints at the column meant.
const TYPO = `SELECT a.name AS account,
       i.number,
       i.amout_cents / 100.0 AS owed,
       i.due_at
FROM billing.invoices i
JOIN app.accounts a ON a.id = i.account_id
WHERE i.status = 'overdue'
ORDER BY i.due_at;`;

// What the history lists, oldest first, each with the minutes before the demo's last moment it ran: one of them
// failed. Each line is short enough that the drawer does not wrap it.
const EARLIER = [
  { ago: 38, sql: "SELECT count(*) FROM app.monitors WHERE paused;" },
  { ago: 21, sql: "SELECT * FROM app.incident WHERE resolved_at IS NULL;" },
  {
    ago: 19,
    sql: `SELECT m.name AS monitor, i.severity, i.cause
FROM app.incidents i
JOIN app.monitors m ON m.id = i.monitor_id
WHERE i.resolved_at IS NULL
ORDER BY i.started_at DESC;`,
  },
  {
    ago: 3,
    sql: `SELECT region, count(*) FROM app.monitors
GROUP BY region ORDER BY count(*) DESC;`,
  },
];

export const shots: Shot[] = [
  {
    name: "editor-plan",
    viewport: { width: 1280, height: 980 },
    scene: (stage) => plan(stage, true),
  },
  closeUp(
    "editor-complete",
    { width: 1060, height: 640 },
    0,
    async (stage) => {
      const { page } = stage;
      await stage.workspace("acme-prod");
      await stage.query(TYPING, false);
      await split(page, 360);
      await page
        .locator(".query-pane")
        .getByRole("textbox", { name: /editor$/ })
        .focus();
      await page.keyboard.type("i.", { delay: 80 });
      await page.locator(".cm-tooltip-autocomplete").getByText("subscription_id").waitFor();
      return [tabs(page), toolbar(page), page.locator(".query-editor")];
    },
    true,
  ),
  closeUp("editor-transaction", { width: 1280, height: 540 }, 0, async (stage) => {
    await transaction(stage, RESUME, true);
    return [tabs(stage.page), stage.page.locator(".query-pane")];
  }),
  {
    name: "editor-saved",
    viewport: { width: 1280, height: 747 },
    scene: savedQuery,
  },
  {
    name: "editor-activity",
    viewport: { width: 1280, height: 570 },
    scene: (stage) => activity(stage, true),
  },
  {
    // The catalog's billing schema open beside the tab, the statement whole in the editor, and the grid ending on a
    // row, wherever the window's foot is.
    name: "query-tab",
    viewport: { width: 1024, height: 700 },
    pins: {
      // A line number: the text's own corner sits right under Run's, where the two pins would cover each other.
      editor: (page) =>
        page.locator(".query-editor .cm-lineNumbers .cm-gutterElement", { hasText: /^4$/ }),
      run: (page) => toolbar(page).getByRole("button", { name: "Run", exact: true }),
      more: (page) => toolbar(page).getByRole("button", { name: "More" }),
      switch: (page) => page.locator("wa-radio-group.view-switch"),
      result: (page) => page.locator("wa-data-grid"),
      status: (page) => page.locator(".statusbar-item").first(),
    },
    scene: async (stage) => {
      const { page } = stage;
      await stage.workspace("acme-prod", "billing");
      await stage.query(OVERDUE);
      await fit(page, 200);
      await unfocus(page);
    },
  },
  // The pane beside the sidebar, as wide as a close-up may be, from the tab strip to as far under the error as the
  // error is under the editor.
  closeUp("editor-error", { width: 1000, height: 554 }, 0, async (stage) => {
    const { page } = stage;
    await stage.workspace("acme-prod");
    await stage.query(TYPO, false);
    await split(page, 190);
    await stage.run();
    await page.getByRole("button", { name: /^Go to line/ }).waitFor();
    await unfocus(page);
    return [tabs(page), page.locator(".query-pane")];
  }),
  {
    // The drawer alone, which meets the window's top, foot, and right edge: a margin would add only a strip of the
    // dimmed workspace at its left. Its four statements end over its foot. The pointer on the newest one's open
    // button shows the button, which shows only under a pointer, and names it.
    name: "editor-history",
    viewport: { width: 1024, height: 560 },
    clip: (page) => page.locator("wa-drawer.history-drawer [part~='dialog']"),
    keepPointer: true,
    scene: async (stage) => {
      const { page } = stage;
      // The history keeps when each statement ran by the window's clock, which is moved back for each.
      const now = await page.evaluate(() => Date.now());
      await stage.workspace("acme-prod");
      for (const { ago, sql } of EARLIER) {
        await page.clock.setFixedTime(now - ago * 60_000);
        await stage.run(sql);
      }
      await page.clock.setFixedTime(now);
      // With the sidebar away, the toolbar has room for History.
      await sidebarAway(page);
      await toolbar(page).getByRole("button", { name: "History" }).click();
      const drawer = page.locator("wa-drawer.history-drawer");
      await drawer
        .locator(".history-item")
        .nth(EARLIER.length - 1)
        .waitFor();
      await unfocus(page);
      await drawer.locator(".history-open").first().hover();
      await page.getByText("Open in a new query tab").first().waitFor();
    },
  },
  // The landing's transaction in a window as wide as keeps the toolbar's words, Transaction open among them, with
  // the sidebar put away: the close-up is the window's left part, from the tab strip to the foot of the results,
  // ending past More and short of the run's status.
  framed("query-transaction", { width: 900, height: 480 }, async (stage) => {
    const { page } = stage;
    await transaction(stage, RESUME_NARROW, false);
    // More sits against the run's status, which ends the toolbar, so a run that took 10 ms or more, a digit longer
    // to write, moves it, and the close-up's edge with it: such a run is rolled back and made again.
    const status = page.locator(".query-status");
    for (let attempt = 0; /\d{2,} ms/.test(await status.innerText()); attempt++) {
      if (attempt === 10) throw new Error("query-transaction: every run took 10 ms or more");
      await toolbar(page).getByRole("button", { name: "Rollback" }).click();
      const note = toast(page, "Rolled back the transaction");
      await note.waitFor();
      await note.waitFor({ state: "hidden" });
      await resume(stage);
    }
    return async () => {
      const strip = await settledBox(tabs(page));
      const more = await settledBox(toolbar(page).getByRole("button", { name: "More" }));
      const pane = await settledBox(page.locator(".query-pane"));
      return {
        x: 0,
        y: Math.floor(strip.y),
        width: Math.ceil(more.x + more.width + 8),
        height: Math.ceil(pane.y + pane.height) - Math.floor(strip.y),
      };
    };
  }),
  {
    // The tree with the sidebar away, as wide as the landing's, down to the end of the index scan the join reads.
    name: "query-plan",
    viewport: { width: 1024, height: 980 },
    scene: (stage) => plan(stage, false),
  },
  {
    // The landing's sessions at a docs page's width: the window ends under the last of them.
    name: "server-activity",
    viewport: { width: 1024, height: 528 },
    scene: (stage) => activity(stage, false),
  },
  {
    // The landing's saved query at a docs page's width: the grid ends on a row, and the Saved view's list on a
    // chart.
    name: "saved-query",
    viewport: { width: 1024, height: 747 },
    scene: savedQuery,
  },
];
