import { expect, type Locator, type Page, test } from "@playwright/test";

import { connect, connectionMenu, expectAccessible, postgres } from "./helpers";

// The step debugger on PostgreSQL's own, pldbgapi: a function that calls another and writes a row, in a schema of
// the spec's own. The lines are the ones the server counts, its CREATE header's four before the body.
const setup = [
  "CREATE EXTENSION IF NOT EXISTS pldbgapi",
  "DROP SCHEMA IF EXISTS e2e_debugger CASCADE",
  "CREATE SCHEMA e2e_debugger",
  "CREATE TABLE e2e_debugger.orders (id int PRIMARY KEY, total numeric NOT NULL, status text NOT NULL)",
  "INSERT INTO e2e_debugger.orders VALUES (1, 150, 'open')",
  `CREATE FUNCTION e2e_debugger.discount_for(amount numeric) RETURNS numeric LANGUAGE plpgsql AS $$
BEGIN
  RETURN round(amount * 0.10, 2);
END $$`,
  `CREATE FUNCTION e2e_debugger.settle(order_id integer, note text) RETURNS numeric LANGUAGE plpgsql AS $$
DECLARE
  amount numeric;
  discount numeric := 0;
BEGIN
  SELECT total INTO amount FROM e2e_debugger.orders WHERE id = order_id FOR UPDATE;
  discount := e2e_debugger.discount_for(amount);
  amount := amount - discount;
  UPDATE e2e_debugger.orders SET total = amount, status = note WHERE id = order_id;
  RAISE NOTICE 'settled order % for %', order_id, amount;
  RETURN amount;
END $$`,
  `CREATE FUNCTION e2e_debugger.count_to(n integer) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE
  i integer := 0;
BEGIN
  WHILE i < n LOOP
    i := i + 1;
  END LOOP;
  RETURN i;
END $$`,
];
const COUNTS = 9;
const CALLS = 10;
const WRITES = 12;
const NOTICE = 13;

// Each test holds its screens to axe in both schemes, which is most of its time.
test.describe.configure({ mode: "serial", timeout: 120_000 });

test.beforeEach(async () => {
  await postgres(...setup);
});

test.afterAll(async () => {
  await postgres("DROP SCHEMA IF EXISTS e2e_debugger CASCADE");
});

const pane = ".routine-pane";
const state = (page: Page) => page.locator(".debug-state");
const source = (page: Page) => page.locator(`${pane} .cm-content`);
const bar = (page: Page) => page.getByRole("toolbar", { name: "Debugger" });
const said = (page: Page, text: string | RegExp) =>
  page.locator("[role=status]", { hasText: text });
const asked = (page: Page) => page.locator("wa-dialog[open]");
/** ended is how the last run ended, said once over the source. */
const ended = (page: Page) => page.locator(`${pane} .debug-outcome`);

/** orderIs waits for the row the function settles to be as given and locked by nobody: the run's session is gone. */
async function orderIs(total: string, status: string) {
  const row = () =>
    postgres(
      "SELECT total::text, status FROM e2e_debugger.orders WHERE id = 1 FOR UPDATE NOWAIT",
    ).then(
      ([found]) => found,
      () => "locked",
    );
  await expect.poll(row).toEqual({ total, status });
}

/** opened connects, and opens a function's tab. */
async function opened(
  page: Page,
  options?: Parameters<typeof connect>[1],
  routine = "settle(integer, text)",
) {
  await connect(page, options);
  const [workspace] = /^\/c\/[^/]+/.exec(new URL(page.url()).pathname) ?? [];
  await page.goto(`${workspace}/r/e2e_debugger/${encodeURIComponent(routine)}`);
  await expect(source(page)).toContainText(routine.split("(")[0]!);
  // A run keeps its stream open, so the network is idle for the last time before one starts.
  await page.waitForLoadState("networkidle");
}

/** settles opens the function that settles an order, with its arguments filled in. */
async function settles(page: Page, options?: Parameters<typeof connect>[1]) {
  await opened(page, options);
  await filled(page);
}

async function filled(page: Page) {
  await page.getByRole("textbox", { name: "order_id value" }).fill("1");
  await page.getByRole("textbox", { name: "note value" }).fill("settled");
}

/** beside clicks left of a line's number, where a breakpoint is set and removed. */
async function beside(page: Page, line: number) {
  await page
    .locator(`${pane} .cm-lineNumbers .cm-gutterElement`)
    .getByText(String(line), { exact: true })
    .click();
}

/** pausedAt waits for the run to stand on a line, which is said aloud as well as shown. */
async function pausedAt(page: Page, line: number, why: string) {
  await expect(state(page)).toContainText(`line ${line}`);
  await expect(state(page)).toContainText(why);
  await expect(said(page, `Paused on line ${line} of`)).toHaveCount(1);
}

/** inBothSchemes holds the routine's pane, or a dialog over it, to axe in the light scheme and the dark. */
async function inBothSchemes(page: Page, what: string, within = pane) {
  for (const colorScheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme });
    await expectAccessible(
      page,
      `${what}, ${colorScheme}, ${page.viewportSize()?.width} wide`,
      within,
    );
  }
}

/** shortPause gives the next run a pause limit of seconds: the screen offers none that a test could wait out. */
async function shortPause(page: Page, seconds: number) {
  await page.route("**/dbselect.v1.DebugService/StartDebug", async (route) => {
    const sent = route.request().postDataBuffer() ?? Buffer.alloc(5);
    const message = JSON.parse(sent.subarray(5).toString()) as Record<string, unknown>;
    const body = Buffer.from(JSON.stringify({ ...message, pauseLimit: `${seconds}s` }));
    const head = Buffer.alloc(5);
    head.writeUInt32BE(body.length, 1);
    await route.continue({ postData: Buffer.concat([head, body]) });
  });
}

test("stops at a breakpoint, steps into a call and back, sets a variable, and keeps what the run wrote", async ({
  page,
}) => {
  await settles(page);
  await beside(page, CALLS);
  await expect(page.locator(`${pane} .cm-debug-point`)).toHaveCount(1);
  // A key sets one on the line the cursor is in, and a reload keeps both.
  await page.locator(`${pane} .cm-line`, { hasText: "UPDATE e2e_debugger.orders" }).click();
  await page.keyboard.press("F9");
  await expect(page.locator(`${pane} .cm-debug-point`)).toHaveCount(2);
  await page.reload();
  await expect(page.locator(`${pane} .cm-debug-point`)).toHaveCount(2);
  await filled(page);
  await inBothSchemes(page, "a routine with breakpoints");

  // What a run would hold is in view before it starts.
  await page.getByRole("tab", { name: "Debugger" }).click();
  const before = page.getByRole("tabpanel", { name: "Debugger" });
  await expect(before.getByText("e2e_debugger.orders")).toBeVisible();
  await expect(
    before.getByText("At its end you keep what it wrote or roll it back."),
  ).toBeVisible();
  await inBothSchemes(page, "what a debugged run would hold");

  await page.keyboard.press("F5");
  await pausedAt(page, CALLS, "at a breakpoint");
  const variables = page.getByRole("treegrid", { name: /^Variables of / });
  await expect(variables.getByRole("row", { name: /^amount/ })).toContainText("150");
  await expect(page.getByRole("region", { name: "What it holds" })).toContainText("orders");
  await inBothSchemes(page, "a paused routine");

  // Into the function the line calls: its source takes the editor's place, and the stack leads back.
  await page.keyboard.press("F11");
  const stack = page.getByRole("navigation", { name: "Call stack" });
  await expect(stack.locator("[aria-current=location]")).toContainText("discount_for");
  await expect(source(page)).toContainText("round(amount * 0.10, 2)");
  await expect(state(page)).toContainText("after a step");
  await inBothSchemes(page, "a routine stepped into");
  await stack.getByRole("button", { name: /settle/ }).click();
  await expect(source(page)).toContainText("UPDATE e2e_debugger.orders");
  await page.keyboard.press("Shift+F11");
  await expect(stack).toHaveCount(0);
  await expect(state(page)).toContainText("of e2e_debugger.settle");

  // On to the write, with the amount changed on the way: one value, not an expression.
  await page.keyboard.press("F5");
  await pausedAt(page, WRITES, "at a breakpoint");
  await expect(variables.getByRole("row", { name: /^discount/ })).toContainText("15.00");
  await variables.getByRole("button", { name: "Set amount" }).click();
  const field = variables.getByRole("textbox", { name: "New value of amount" });
  await field.fill("not a number");
  await page.keyboard.press("Enter");
  await expect(variables.getByRole("alert")).toBeVisible();
  await inBothSchemes(page, "a value the database refuses");
  await field.fill("99");
  await page.keyboard.press("Enter");
  await expect(variables.getByRole("row", { name: /^amount/ })).toContainText("99");
  await expect(variables.getByRole("row", { name: /^amount/ })).toContainText("was 135.00");

  // It returns, and nothing is committed until it is kept.
  await page.keyboard.press("F5");
  await expect(state(page)).toContainText("Keep what it wrote, or roll it back?");
  await expect(said(page, "Keep what it wrote, or roll it back?")).toHaveCount(1);
  await expect(page.getByRole("tabpanel", { name: "Output" }).locator("dd")).toHaveText("99");
  await expect(bar(page).getByRole("button", { name: "Step over" })).toBeDisabled();
  await inBothSchemes(page, "a routine that returned");
  await page.getByRole("tab", { name: /^Messages/ }).click();
  await expect(page.getByRole("tabpanel", { name: "Messages" })).toContainText(
    "settled order 1 for 99",
  );
  await expect(postgres("SELECT status FROM e2e_debugger.orders")).resolves.toEqual([
    { status: "open" },
  ]);
  await state(page).getByRole("button", { name: "Keep" }).click();
  await expect(ended(page)).toContainText("It returned, and what it wrote is committed.");
  await orderIs("99", "settled");
  await inBothSchemes(page, "a run that was kept");
});

test("rolls back what a run wrote, when it is stopped and when it has returned", async ({
  page,
}) => {
  await settles(page);
  await beside(page, NOTICE);
  await page.keyboard.press("F5");
  await pausedAt(page, NOTICE, "at a breakpoint");
  await page.keyboard.press("Shift+F5");
  await expect(ended(page)).toContainText("You stopped it before its end.");
  await orderIs("150", "open");

  // Rolled back is what it gets where nothing else is chosen: the button the strip leads with.
  // A key pressed in the moment after a run's end starts no other: it may have been meant for that run.
  await expect(async () => {
    if (!(await bar(page).isVisible())) {
      await page.keyboard.press("F5");
    }
    await expect(state(page)).toContainText(`line ${NOTICE}`, { timeout: 2_000 });
  }).toPass();
  await page.keyboard.press("F5");
  await expect(state(page)).toContainText("Keep what it wrote, or roll it back?");
  await state(page).getByRole("button", { name: "Roll back" }).click();
  await expect(ended(page)).toContainText("It returned. What it wrote is rolled back.");
  await orderIs("150", "open");
});

test("asks before a run on a connection that confirms writes, naming what it would lock", async ({
  page,
}) => {
  await settles(page, { confirmWrites: true });
  await beside(page, NOTICE);
  await page.keyboard.press("F5");
  await expect(asked(page)).toContainText("e2e_debugger.orders");
  await expect(asked(page)).toContainText("UPDATE");
  await expect(asked(page)).toContainText("2 minutes");
  await inBothSchemes(page, "the question before a debugged run", "wa-dialog[open]");
  await asked(page).getByRole("button", { name: "Cancel" }).click();
  await expect(asked(page)).toHaveCount(0);
  await expect(bar(page)).toHaveCount(0);

  await page.keyboard.press("F5");
  await asked(page).getByRole("button", { name: "Debug", exact: true }).click();
  await pausedAt(page, NOTICE, "at a breakpoint");
  await expect(state(page)).toContainText(/ends in 1:\d\d/);
  await page.keyboard.press("Shift+F5");
  await expect(ended(page)).toContainText("You stopped it before its end.");
  await orderIs("150", "open");
});

test("ends a run that stands paused past its limit, and gives one more time when asked", async ({
  page,
}) => {
  await settles(page);
  await beside(page, NOTICE);
  await shortPause(page, 6);
  await page.keyboard.press("F5");
  await pausedAt(page, NOTICE, "at a breakpoint");
  // Under a minute the strip says so aloud, and More time starts the limit again.
  await expect(
    page.getByRole("alert").filter({ hasText: "Less than a minute is left" }),
  ).toHaveCount(1);
  await expect(state(page)).toContainText(/ends in 0:0[0-3]/);
  await state(page).getByRole("button", { name: "More time" }).click();
  await expect(state(page)).toContainText(/ends in 0:0[456]/);
  await expect(ended(page)).toContainText(/It stood longer than .+, so it was stopped\./, {
    timeout: 15_000,
  });
  await orderIs("150", "open");
  await inBothSchemes(page, "a run that stood too long");
});

test("stops a paused run and rolls it back when its tab is closed, after asking", async ({
  page,
}) => {
  await settles(page);
  await beside(page, NOTICE);
  await page.keyboard.press("F5");
  await pausedAt(page, NOTICE, "at a breakpoint");
  const tabs = page.getByRole("navigation", { name: "Open tabs" });
  await expect(tabs.getByText("Debugging: paused")).toHaveCount(1);
  await tabs.getByRole("button", { name: "Close settle(integer, text)" }).click();
  await expect(asked(page)).toContainText("Closing the tab stops it");
  await inBothSchemes(page, "the question before a debugged tab closes", "wa-dialog[open]");
  await asked(page).getByRole("button", { name: "Cancel" }).click();
  await expect(asked(page)).toHaveCount(0);
  await expect(state(page)).toContainText(`line ${NOTICE}`);

  await tabs.getByRole("button", { name: "Close settle(integer, text)" }).click();
  await asked(page).getByRole("button", { name: "Stop and close" }).click();
  await expect(tabs.getByRole("button", { name: "Close settle(integer, text)" })).toHaveCount(0);
  await orderIs("150", "open");
});

test("stops a paused run and rolls it back when the connection is closed, after asking", async ({
  page,
}) => {
  await settles(page);
  await beside(page, NOTICE);
  await page.keyboard.press("F5");
  await pausedAt(page, NOTICE, "at a breakpoint");
  await connectionMenu(page, "Disconnect");
  await expect(asked(page)).toContainText(
    "A routine is being debugged. It is stopped, and what it wrote is rolled back.",
  );
  await asked(page).getByRole("button", { name: "Stop and disconnect" }).click();
  await expect(page.getByRole("heading", { name: "Connect to a database" })).toBeVisible();
  await orderIs("150", "open");
});

test("marks no line in a routine that was replaced under the run", async ({ page }) => {
  await settles(page);
  await beside(page, CALLS);
  await page.keyboard.press("F5");
  await pausedAt(page, CALLS, "at a breakpoint");
  await expect(page.locator(`${pane} .cm-debug-stand-line`)).toContainText("discount_for(amount)");
  const settle = setup.find((sql) => sql.includes("e2e_debugger.settle"))!;
  await postgres(
    settle
      .replace("CREATE", "CREATE OR REPLACE")
      .replace("DECLARE", "-- One line,\n-- and another.\nDECLARE"),
  );
  await page.getByRole("button", { name: "Catalog options" }).click();
  await page.getByRole("menuitem", { name: "Refresh" }).click();
  await expect(source(page)).toContainText("-- and another.");
  await expect(page.locator(pane)).toContainText("was replaced while it was being debugged");
  await expect(page.locator(`${pane} .cm-debug-stand-line`)).toHaveCount(0);
  await inBothSchemes(page, "a routine replaced under its run");
  await page.keyboard.press("F10");
  await expect(state(page)).toContainText("after a step");
  await expect(page.locator(`${pane} .cm-debug-stand-line`)).toHaveCount(0);
  await page.keyboard.press("Shift+F5");
  await orderIs("150", "open");

  // The next run reads it as it is, and the breakpoint is on a line with no code now: it moves to the next.
  await expect(async () => {
    if (!(await bar(page).isVisible())) {
      await page.keyboard.press("F5");
    }
    await expect(state(page)).toContainText(`line ${CALLS + 1}`, { timeout: 2_000 });
  }).toPass();
  await expect(page.locator(`${pane} .cm-debug-stand-line`)).toContainText("SELECT total INTO");
  await expect(page.locator(pane)).not.toContainText("was replaced while");
  await page.keyboard.press("Shift+F5");
  await orderIs("150", "open");
});

/**
 * counting opens the function that counts to 8 with a breakpoint in its loop, and returns the list of breakpoints and
 * the form in which one is told what to wait for.
 */
async function counting(page: Page) {
  await opened(page, undefined, "count_to(integer)");
  await page.getByRole("textbox", { name: "n value" }).fill("8");
  await beside(page, COUNTS);
  await page.getByRole("tab", { name: "Debugger" }).click();
  const points = page.getByRole("region", { name: "Breakpoints" });
  return { points, when: points.getByRole("form", { name: /^When line 9 of / }) };
}

/** atLeast writes the condition that i is a number or more. */
async function atLeast(when: Locator, value: string) {
  await when.getByRole("textbox", { name: "Variable" }).fill("i");
  await when.getByRole("combobox", { name: "Comparison" }).click();
  await when.getByRole("option", { name: ">=" }).click();
  await when.getByRole("textbox", { name: "Value" }).fill(value);
}

test("stops at a breakpoint only when its condition holds, and says when one cannot be judged", async ({
  page,
}) => {
  const { points, when } = await counting(page);
  await points.getByRole("button", { name: /^Stop only when/ }).click();
  await when.getByRole("button", { name: "Set", exact: true }).click();
  await expect(when.getByRole("alert")).toHaveText(
    "Name the variable to compare, or give the pass to stop at.",
  );
  await atLeast(when, "3");
  await inBothSchemes(page, "a breakpoint's condition", ".debug-when");
  await page.keyboard.press("Enter");
  await expect(points.getByRole("button", { name: /^only when/ })).toContainText(
    "only when i >= 3",
  );
  await expect(page.locator(`${pane} .cm-debug-point-when`)).toHaveCount(1);

  // It goes by while i is 0, 1, and 2, and stops with 3.
  await page.keyboard.press("F5");
  await pausedAt(page, COUNTS, "at a breakpoint");
  const variables = page.getByRole("treegrid", { name: /^Variables of / });
  await expect(variables.getByRole("row", { name: /^i\b/ })).toContainText("3");

  // A condition on a variable the function has not stops the run rather than let it pass unseen.
  await points.getByRole("button", { name: /^only when/ }).click();
  await when.getByRole("textbox", { name: "Variable" }).fill("nothing");
  await page.keyboard.press("Enter");
  await page.keyboard.press("F5");
  await expect(page.locator(".debug-bar")).toContainText("condition could not be judged");
  await expect(said(page, "condition could not be judged")).toHaveCount(1);
  await expect(variables.getByRole("row", { name: /^i\b/ })).toContainText("4");
  await inBothSchemes(page, "a condition that could not be judged");

  // Without one it stops every time again.
  await points.getByRole("button", { name: /^only when/ }).click();
  await when.getByRole("button", { name: "Stop every time" }).click();
  await expect(page.locator(`${pane} .cm-debug-point-when`)).toHaveCount(0);
  await page.keyboard.press("F5");
  await pausedAt(page, COUNTS, "at a breakpoint");
  await expect(variables.getByRole("row", { name: /^i\b/ })).toContainText("5");
  await page.keyboard.press("Shift+F5");
  await expect(ended(page)).toContainText("You stopped it before its end.");
});

test("goes by a breakpoint until its pass has come, counting beside it, and stops each time from then on", async ({
  page,
}) => {
  // A phone's width, and no pointer: the button, the field, and Enter.
  await page.setViewportSize({ width: 390, height: 780 });
  const { points, when } = await counting(page);
  await points.getByRole("button", { name: /^Stop only when/ }).focus();
  await page.keyboard.press("Enter");
  const pass = when.getByRole("spinbutton", { name: "Stop at pass" });
  await pass.focus();
  await page.keyboard.insertText("0");
  await page.keyboard.press("Enter");
  await expect(when.getByRole("alert")).toHaveText("A pass is a whole number, from 1 on.");
  await pass.fill("4");
  // axe takes a select that the pane has scrolled out of sight for one without a label.
  await when.getByRole("combobox", { name: "Comparison" }).scrollIntoViewIfNeeded();
  await inBothSchemes(page, "a breakpoint's pass", ".debug-when");
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth),
    "the form fits the window's width",
  ).toBe(true);
  await page.keyboard.press("Enter");
  await expect(points.getByRole("button", { name: /^from pass 4/ })).toBeVisible();
  await expect(page.locator(`${pane} .cm-debug-point-when`)).toHaveCount(1);

  // It goes by while i is 0, 1, and 2, and stops at the fourth pass with 3.
  const count = points.locator(".debug-point-pass");
  await page.keyboard.press("F5");
  await pausedAt(page, COUNTS, "at a breakpoint");
  await page.getByRole("tab", { name: "Debugger" }).click();
  const variables = page.getByRole("treegrid", { name: /^Variables of / });
  await expect(variables.getByRole("row", { name: /^i\b/ })).toContainText("3");
  await expect(count).toHaveText("pass 4");
  await expect(count).toBeInViewport();
  await inBothSchemes(page, "a breakpoint that stopped at its pass");

  // From then on it stops each time.
  await page.keyboard.press("F5");
  await expect(variables.getByRole("row", { name: /^i\b/ })).toContainText("4");
  await expect(count).toHaveText("pass 5");

  // With a condition only the passes on which it holds count, anew: i is 6, then 7.
  await points.getByRole("button", { name: /^from pass 4/ }).focus();
  await page.keyboard.press("Enter");
  await atLeast(when, "6");
  await pass.fill("2");
  await page.keyboard.press("Enter");
  await expect(points.getByRole("button", { name: /^only when/ })).toContainText(
    "only when i >= 6, from pass 2",
  );
  await expect(count).toHaveText("pass 0 of 2");
  await page.keyboard.press("F5");
  await expect(variables.getByRole("row", { name: /^i\b/ })).toContainText("7");
  await expect(count).toHaveText("pass 2");

  await page.keyboard.press("Shift+F5");
  await expect(ended(page)).toContainText("You stopped it before its end.");
});

test("fits a phone, by keyboard alone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 780 });
  await settles(page);
  await beside(page, CALLS);
  await inBothSchemes(page, "a routine with a breakpoint");
  await page.keyboard.press("F5");
  await pausedAt(page, CALLS, "at a breakpoint");
  await inBothSchemes(page, "a paused routine");

  // Every step is a button as well as a key, and none is pushed off the bar.
  for (const name of ["Continue", "Step over", "Step into", "Step out", "Stop"]) {
    await expect(bar(page).getByRole("button", { name, exact: true })).toBeInViewport();
  }
  await page.keyboard.press("F10");
  await pausedAt(page, CALLS + 1, "after a step");

  // The variables are a tree of rows: the arrows move in it, and Enter sets the one it stands on.
  await page.getByRole("tab", { name: "Debugger" }).click();
  const variables = page.getByRole("treegrid", { name: /^Variables of / });
  await variables.getByRole("row", { name: /^order_id/ }).focus();
  await page.keyboard.press("End");
  await expect(variables.getByRole("row", { name: /^discount/ })).toBeFocused();
  await page.keyboard.press("Enter");
  await page.keyboard.insertText("50");
  await page.keyboard.press("Enter");
  await expect(variables.getByRole("row", { name: /^discount/ })).toContainText("was 15.00");
  await inBothSchemes(page, "a variable that was set");

  await page.keyboard.press("F5");
  await expect(state(page)).toContainText("Keep what it wrote, or roll it back?");
  await inBothSchemes(page, "a routine that returned");
  await state(page).getByRole("button", { name: "Roll back" }).press("Enter");
  await expect(ended(page)).toContainText("It returned. What it wrote is rolled back.");
  await inBothSchemes(page, "a run that was rolled back");
});
