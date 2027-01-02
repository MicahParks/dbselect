// The shots of the step debugger: the package of Acme's ledger in Oracle that charges late fees, and its warehouse's
// function in PostgreSQL that allocates stock to an order, each paused where its numbers can be read.
import { type Config, withConnection } from "./config.ts";
import { drag } from "./charts.ts";
import { asSuperuser, owner, POSTGRES } from "./demo.ts";
import { closeUp } from "./editor.ts";
import { compose } from "./fleet.ts";
import { dialogBox, type Shot, type Stage, unfocus } from "./stage.ts";

type Page = Stage["page"];

const ERP = "ERP";
const PASSWORD = "Acme-erp-1";
const erp = (config: Config): Config => ({
  ...config,
  connections: config.connections.map((c) =>
    c.name === "erp"
      ? { ...c, host: "localhost", port: 1522, database: "FREEPDB1", password: PASSWORD }
      : c,
  ),
});

const INVOICING = `CREATE OR REPLACE PACKAGE BODY invoicing IS
  g_grace_days NUMBER := 14;
  g_rate       NUMBER := 0.015;

  FUNCTION late_fee (p_amount IN NUMBER, p_days IN NUMBER) RETURN NUMBER IS
    l_months NUMBER;
    l_fee    NUMBER := 0;
  BEGIN
    IF p_days > g_grace_days THEN
      l_months := CEIL(p_days / 30);
      l_fee := ROUND(p_amount * g_rate * l_months, 2);
    END IF;
    RETURN l_fee;
  END late_fee;

  PROCEDURE charge_late_fees (p_as_of IN DATE, p_charged OUT NUMBER) IS
    CURSOR c_overdue IS
      SELECT * FROM invoices
       WHERE paid_on IS NULL AND due_on < p_as_of ORDER BY due_on;
    l_invoice invoices%ROWTYPE;
    l_fee     NUMBER;
  BEGIN
    p_charged := 0;
    OPEN c_overdue;
    LOOP
      FETCH c_overdue INTO l_invoice;
      EXIT WHEN c_overdue%NOTFOUND;
      l_fee := late_fee(l_invoice.amount, p_as_of - l_invoice.due_on);
      UPDATE invoices SET late_fee = l_fee WHERE invoice_no = l_invoice.invoice_no;
      INSERT INTO ledger_entries (invoice_no, kind, amount)
      VALUES (l_invoice.invoice_no, 'late fee', l_fee);
      p_charged := p_charged + l_fee;
    END LOOP;
    CLOSE c_overdue;
  END charge_late_fees;
END invoicing;`;
// The line that works a fee out.
const FEE = 11;

const sysdba = (sql: string) =>
  compose(
    "oracle",
    ["sqlplus", "-S", "-L", "/", "as", "sysdba"],
    `SET DEFINE OFF\nWHENEVER SQLERROR EXIT FAILURE\nALTER SESSION SET CONTAINER = FREEPDB1;\n${sql}\nEXIT\n`,
  );

async function closeLedger() {
  await sysdba(`BEGIN
  FOR s IN (SELECT sid, serial# AS serial FROM v$session WHERE username = '${ERP}') LOOP
    EXECUTE IMMEDIATE 'ALTER SYSTEM KILL SESSION ''' || s.sid || ',' || s.serial || ''' IMMEDIATE';
  END LOOP;
  EXECUTE IMMEDIATE 'DROP USER ${ERP} CASCADE';
EXCEPTION WHEN OTHERS THEN IF SQLCODE <> -1918 THEN RAISE; END IF;
END;
/`);
}

// The ledger's schema, its package compiled at a level: a debugger stops in one compiled at 1.
async function openLedger(level: number) {
  await closeLedger();
  await sysdba(`CREATE USER ${ERP} IDENTIFIED BY "${PASSWORD}" QUOTA UNLIMITED ON users;
GRANT CREATE SESSION, CREATE TABLE, CREATE PROCEDURE, DEBUG CONNECT SESSION, SELECT_CATALOG_ROLE TO ${ERP};
ALTER SESSION SET CURRENT_SCHEMA = ${ERP};
ALTER SESSION SET PLSQL_OPTIMIZE_LEVEL = ${level};
CREATE TABLE invoices (invoice_no VARCHAR2(12) PRIMARY KEY, customer VARCHAR2(60) NOT NULL, amount NUMBER(10, 2) NOT NULL,
  due_on DATE NOT NULL, paid_on DATE, late_fee NUMBER(10, 2));
CREATE TABLE ledger_entries (invoice_no VARCHAR2(12) NOT NULL, kind VARCHAR2(20) NOT NULL, amount NUMBER(10, 2) NOT NULL);
INSERT INTO invoices VALUES ('INV-20418', 'Ashdown Logistics', 4860, DATE '2026-08-17', NULL, NULL);
INSERT INTO invoices VALUES ('INV-20433', 'Harbor Freightways', 1275.5, DATE '2026-09-04', NULL, NULL);
INSERT INTO invoices VALUES ('INV-20457', 'Calder & Sons', 920, DATE '2026-10-06', NULL, NULL);
INSERT INTO invoices VALUES ('INV-20460', 'Pinewood Dairy', 2310, DATE '2026-10-09', DATE '2026-10-02', NULL);
COMMIT;
CREATE OR REPLACE PACKAGE invoicing IS
  PROCEDURE charge_late_fees (p_as_of IN DATE, p_charged OUT NUMBER);
END invoicing;
/
${INVOICING}
/`);
}

const WAREHOUSE = "acme_warehouse";
const warehouse = withConnection({
  name: "warehouse",
  engine: "postgresql",
  ...POSTGRES,
  database: WAREHOUSE,
});

const closeWarehouse = () =>
  asSuperuser("postgres", `DROP DATABASE IF EXISTS ${WAREHOUSE} WITH (FORCE)`);

async function openWarehouse() {
  await closeWarehouse();
  await asSuperuser("postgres", `CREATE DATABASE ${WAREHOUSE} OWNER ${POSTGRES.username}`);
  await asSuperuser(
    WAREHOUSE,
    "CREATE SCHEMA debugger",
    "CREATE EXTENSION pldbgapi SCHEMA debugger",
    `GRANT USAGE ON SCHEMA debugger TO ${POSTGRES.username}`,
    `GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA debugger TO ${POSTGRES.username}`,
  );
  const client = owner(undefined, WAREHOUSE);
  await client.connect();
  try {
    await client.query(`CREATE TABLE orders (id int PRIMARY KEY, customer text NOT NULL, status text NOT NULL);
CREATE TABLE stock (sku text PRIMARY KEY, bin text NOT NULL, on_hand int NOT NULL);
CREATE TABLE order_lines (order_id int REFERENCES orders, sku text REFERENCES stock, quantity int NOT NULL, PRIMARY KEY (order_id, sku));
CREATE TABLE backorders (order_id int REFERENCES orders, sku text REFERENCES stock, quantity int NOT NULL);
INSERT INTO orders VALUES (7120, 'Harbor Freightways', 'open'), (7121, 'Calder & Sons', 'open');
INSERT INTO stock VALUES ('CRATE-60', 'A-04', 88), ('PALLET-EU', 'B-11', 40), ('STRAP-5M', 'C-02', 17), ('WRAP-500', 'C-09', 260);
INSERT INTO order_lines VALUES (7121, 'CRATE-60', 12), (7121, 'PALLET-EU', 6), (7121, 'STRAP-5M', 25), (7121, 'WRAP-500', 4);
CREATE FUNCTION allocate_stock(p_order integer) RETURNS integer LANGUAGE plpgsql AS $function$
DECLARE
  v_sku text;
  v_wanted integer;
  v_on_hand integer;
  v_short integer;
  v_lines_short integer := 0;
BEGIN
  FOR v_sku, v_wanted IN
    SELECT sku, quantity FROM order_lines WHERE order_id = p_order ORDER BY sku
  LOOP
    SELECT on_hand INTO v_on_hand FROM stock WHERE sku = v_sku FOR UPDATE;
    v_short := greatest(v_wanted - v_on_hand, 0);
    UPDATE stock SET on_hand = on_hand - (v_wanted - v_short) WHERE sku = v_sku;
    IF v_short > 0 THEN
      INSERT INTO backorders VALUES (p_order, v_sku, v_short);
      v_lines_short := v_lines_short + 1;
    END IF;
  END LOOP;
  UPDATE orders SET status = 'allocated' WHERE id = p_order;
  RETURN v_lines_short;
END $function$`);
  } finally {
    await client.end();
  }
}
// The line that takes an order's goods out of stock, the server's three of its header counted.
const TAKES = 17;
// The first line a run stops at where no breakpoint is set.
const FIRST = 12;

// A routine's tab, its page loaded for the last time before a run, which keeps its stream open.
async function routine(stage: Stage, connection: string, schema: string, id: string) {
  const { page } = stage;
  await stage.workspace(connection, schema);
  const [workspace] = /^\/c\/[^/]+/.exec(new URL(page.url()).pathname)!;
  await page.goto(`${workspace}/r/${schema}/${encodeURIComponent(id)}`);
  await page.locator(".routine-pane .cm-content").waitFor();
  await page.waitForLoadState("networkidle");
}

const sidebarAway = (page: Page) =>
  page.getByRole("button", { name: "Sidebar", exact: true }).click();

const panel = (page: Page) => page.getByRole("tabpanel", { name: "Debugger" });

async function pausedAt(page: Page, line: number) {
  await page.locator(".debug-state", { hasText: `line ${line}` }).waitFor({ timeout: 60_000 });
  await page.getByRole("region", { name: "What it holds" }).waitFor();
  await today(page);
}

// The time left is the server's deadline by the page's clock, which stands at the demo's last day until it is set.
async function today(page: Page) {
  await page.clock.setFixedTime(new Date());
  await page
    .locator(".debug-state")
    .getByText(/ in 1(4:\d\d|5:00)$/)
    .waitFor();
}

const gutter = (page: Page, line: number) =>
  page
    .locator(".routine-pane .cm-lineNumbers .cm-gutterElement")
    .getByText(String(line), { exact: true });

async function breakAt(page: Page, line: number) {
  await gutter(page, line).scrollIntoViewIfNeeded();
  await gutter(page, line).click();
}

// The source from one line to another, each whole: scrolled to the first, and the divider drawn up to the last.
async function showing(page: Page, first: number, last: number) {
  const number = async (line: number) =>
    (await gutter(page, line).boundingBox()) ??
    Promise.reject(new Error(`line ${line} is not drawn`));
  const scroller = page.locator(".routine-pane .cm-scroller");
  const top = (await scroller.boundingBox())!.y;
  const away = (await number(first)).y - top;
  await scroller.evaluate((el, by) => el.scrollBy(0, by), away);
  const end = await number(last);
  const divider = page.locator("wa-split-panel.query-split [part~='divider']");
  const from = (await divider.boundingBox())!.y;
  await drag(page, divider, 0, Math.round(end.y + end.height - from));
}

// The package, its procedure picked and given a date, with breakpoints on these lines.
async function fees(stage: Stage, line: number, level = 1) {
  const { page } = stage;
  await openLedger(level);
  await routine(stage, "erp", ERP, "INVOICING");
  await breakAt(page, line);
  await page.getByRole("combobox", { name: "Routine to run" }).click();
  await page.getByRole("option", { name: /^CHARGE_LATE_FEES/ }).click();
  await page.getByRole("textbox", { name: "P_AS_OF value" }).fill("2026-10-31");
}

// The fee of the second invoice, two routines deep, once the first one's is written.
async function charging(stage: Stage, sidebar: boolean) {
  const { page } = stage;
  await fees(stage, FEE);
  await page.keyboard.press("F5");
  await pausedAt(page, FEE);
  await page.keyboard.press("F5");
  await page
    .getByRole("row", { name: /^P_AMOUNT/ })
    .getByText("1275.5")
    .waitFor();
  await page.getByRole("region", { name: "What it holds" }).getByText("ERP.INVOICES").waitFor();
  await today(page);
  if (!sidebar) await sidebarAway(page);
  await showing(page, 5, 17);
  await unfocus(page);
}

async function allocation(stage: Stage) {
  await openWarehouse();
  await routine(stage, "warehouse", "public", "allocate_stock(integer)");
  await stage.page.getByRole("textbox", { name: "p_order value" }).fill("7121");
}

// The breakpoint on the line that takes goods out of stock, its condition written and not set yet.
async function condition(stage: Stage) {
  const { page } = stage;
  await allocation(stage);
  await breakAt(page, TAKES);
  await page.getByRole("tab", { name: "Debugger" }).click();
  await panel(page)
    .getByRole("button", { name: /^Stop only when/ })
    .click();
  const when = panel(page).getByRole("form", { name: /^When line/ });
  await when.getByRole("textbox", { name: "Variable" }).fill("v_short");
  await when.getByRole("combobox", { name: "Comparison" }).click();
  await when.getByRole("option", { name: ">", exact: true }).click();
  await when.getByRole("textbox", { name: "Value" }).fill("0");
  return when;
}

// The run paused at the one line of the order that the stock is short for.
async function short(stage: Stage) {
  const { page } = stage;
  const when = await condition(stage);
  await when.getByRole("button", { name: "Set", exact: true }).click();
  await page.keyboard.press("F5");
  await pausedAt(page, TAKES);
}

const ledger = { engines: ["oracle"], config: erp, watching: true, after: closeLedger };
const stock = { config: warehouse, watching: true, after: closeWarehouse };

// A window whose pane, beside the sidebar, is as wide as a docs page's picture.
const PANE = { width: 1008, height: 1900 };

const section = (page: Page, name: string) => panel(page).getByRole("region", { name });

export const shots: Shot[] = [
  {
    ...stock,
    name: "debugger-window",
    viewport: { width: 1280, height: 920 },
    scene: async (stage) => {
      await short(stage);
      await showing(stage.page, 11, 24);
      await unfocus(stage.page);
    },
    pins: {
      breakpoint: (page) => gutter(page, TAKES),
      variables: (page) => page.getByRole("tab", { name: "Debugger" }),
      step: (page) => page.getByRole("button", { name: /^Step over/ }),
      state: (page) => page.locator(".debug-state"),
    },
  },
  Object.assign(
    closeUp("debugger-before", PANE, 16, async (stage) => {
      const { page } = stage;
      await allocation(stage);
      await breakAt(page, TAKES);
      await page.getByRole("tab", { name: "Debugger" }).click();
      await section(page, "While it is paused").getByText("public.backorders").waitFor();
      await unfocus(page);
      return ["Start", "While it is paused", "Breakpoints"].map((name) => section(page, name));
    }),
    stock,
  ),
  Object.assign(
    closeUp("debugger-condition", PANE, 0, async (stage) => {
      const when = await condition(stage);
      // The form is taller than what the whole source leaves the panel.
      await showing(stage.page, 11, TAKES);
      await unfocus(stage.page);
      return [when.locator("xpath=ancestor::ul")];
    }),
    stock,
  ),
  Object.assign(
    // The third line of the order is the one the stock is short for.
    closeUp("debugger-pass", PANE, 16, async (stage) => {
      const { page } = stage;
      await allocation(stage);
      await breakAt(page, TAKES);
      await page.getByRole("tab", { name: "Debugger" }).click();
      await panel(page)
        .getByRole("button", { name: /^Stop only when/ })
        .click();
      const when = panel(page).getByRole("form", { name: /^When line/ });
      await when.getByRole("spinbutton", { name: "Stop at pass" }).fill("3");
      await when.getByRole("button", { name: "Set", exact: true }).click();
      await page.keyboard.press("F5");
      await pausedAt(page, TAKES);
      await unfocus(page);
      return [section(page, "Breakpoints")];
    }),
    stock,
  ),
  Object.assign(
    closeUp("debugger-holds", PANE, 16, async (stage) => {
      const { page } = stage;
      await short(stage);
      // It waits until the run is gone, and ends with its database.
      const other = owner("returns-desk", WAREHOUSE);
      other.on("error", () => undefined);
      await other.connect();
      other
        .query("UPDATE stock SET on_hand = on_hand + 2 WHERE sku = 'STRAP-5M'")
        .catch(() => undefined)
        .finally(() => other.end());
      const holds = section(page, "What it holds");
      await holds.getByText(/^1 session waits/).waitFor({ timeout: 30_000 });
      await unfocus(page);
      return [holds];
    }),
    stock,
  ),
  {
    ...stock,
    name: "debugger-returned",
    viewport: { width: 1024, height: 620 },
    scene: async (stage) => {
      const { page } = stage;
      await allocation(stage);
      await page.keyboard.press("F5");
      await pausedAt(page, FIRST);
      await page.keyboard.press("F5");
      await page
        .getByText("Keep what it wrote, or roll it back?", { exact: true })
        .waitFor({ timeout: 60_000 });
      await today(page);
      await sidebarAway(page);
      await showing(page, 17, 24);
      await unfocus(page);
    },
  },
  {
    ...ledger,
    name: "debugger-oracle-window",
    viewport: { width: 1280, height: 980 },
    scene: (stage) => charging(stage, true),
  },
  {
    ...ledger,
    name: "debugger",
    viewport: { width: 1024, height: 950 },
    scene: (stage) => charging(stage, false),
  },
  {
    ...ledger,
    name: "debugger-oracle-compile",
    viewport: { width: 1024, height: 900 },
    clip: dialogBox,
    scene: async (stage) => {
      const { page } = stage;
      await fees(stage, FEE, 2);
      await page.getByRole("tab", { name: "Debugger" }).click();
      await panel(page)
        .getByRole("button", { name: /^Compile for debugging/ })
        .click();
      await page.locator("wa-dialog[open] .confirm-body").waitFor();
      await unfocus(page);
    },
  },
];
