// The connect screen's and the connection form's shots: a production connection through an SSH tunnel, the engine
// picker, the tunnel's fields, where a password is kept, a password a command prints, a card whose connect failed,
// and the fields a pooler, SQLite, Oracle's TNS alias, and DynamoDB take. No scene saves, and only connect-failed
// connects, to a port nothing listens on.
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect, type Locator, type Page } from "@playwright/test";
import { chooseEngine, moreOptions, savedCard } from "../tests/screens.ts";
import { closeUp } from "./editor.ts";
import { settledBox, type Shot, unfocus } from "./stage.ts";

// The form keeps the fields of the databases not chosen, hidden: Access has a password of its own.
const password = (page: Page) =>
  page.getByLabel("Password", { exact: true }).filter({ visible: true });

// A close-up is taken from a window taller than the whole form, so nothing scrolls under it.
const TALL = { width: 1280, height: 2800 };

async function choose(page: Page, label: string, option: string) {
  await page.getByRole("combobox", { name: label, exact: true }).click();
  await page.getByRole("option", { name: option, exact: true }).click();
}

async function fill(page: Page, label: string, value: string) {
  await page.getByRole("textbox", { name: label, exact: true }).fill(value);
}

function more(page: Page) {
  return page.locator("wa-details.form-more");
}

function tunnel(page: Page) {
  return more(page).locator("wa-details");
}

async function blank(page: Page, engine?: string) {
  await page.goto("/connect/new");
  await page.getByRole("heading", { name: "New connection" }).waitFor();
  if (engine) await chooseEngine(page, engine);
}

// A field of the form, by its label, with its hint.
function field(page: Page, label: string) {
  return page
    .locator("wa-input, wa-select")
    .filter({ has: page.getByLabel(label, { exact: true }) });
}

// A select opened again once its choice is made, and its list. Opened while its list is still closing, the select
// says it is open and draws no list.
async function reopen(page: Page, label: string) {
  const list = field(page, label).locator("[part~='listbox']");
  await list.waitFor({ state: "hidden" });
  await page.getByRole("combobox", { name: label, exact: true }).click();
  await list.waitFor();
  return list;
}

// Acme's European production database, as its form would be filled in: reached through two jump hosts, its
// password bound for the keyring, opened read-only. Nothing is saved.
async function form(page: Page) {
  await blank(page);
  await fill(page, "Name", "acme-prod-eu");
  await fill(page, "Host", "db.eu-west.acme.internal");
  await fill(page, "Database", "acme");
  await fill(page, "Username", "acme_readonly");
  await password(page).fill("not-a-real-password");
  await choose(page, "SSL mode", "verify-full");
  await more(page).getByText("More options", { exact: true }).click();
  await tunnel(page).getByText("SSH tunnel", { exact: true }).click();
  await fill(page, "SSH host", "eu-admin");
  await fill(page, "SSH user", "deploy");
  await fill(page, "Jump hosts", "ops@bastion.acme.internal, jump-eu");
  await page.getByRole("switch", { name: "Read-only" }).press("Space");
  await unfocus(page);
}

// Scrolls the form until a part sits this far under the app's bar. What is over the part can still change its
// height a moment after the form is filled, which moves it: the part is in place once two looks in a row find it so.
async function below(page: Page, part: Locator, bar: Locator, gap: number) {
  await page.mouse.move(640, 400);
  for (let held = 0, attempt = 0; held < 2; attempt++) {
    if (attempt === 20) throw new Error(`${part} never came to rest under the app's bar`);
    const box = await settledBox(part);
    const top = await settledBox(bar);
    const off = box.y - (top.y + top.height) - gap;
    held = Math.abs(off) < 1 ? held + 1 : 0;
    if (held === 0) await page.mouse.wheel(0, off);
    await page.waitForTimeout(250);
  }
}

// Sizes the window so that the form's bar, which stays at its foot, sits this far under a part: what follows the
// part is then under the bar, as it is in any window shorter than the form.
async function under(page: Page, part: Locator, gap: number) {
  const box = await part.boundingBox();
  const bar = await page.locator(".form-bar").boundingBox();
  if (!box || !bar) throw new Error(`nothing is drawn for ${part} or the form's bar`);
  await page.setViewportSize({
    width: page.viewportSize()!.width,
    height: Math.ceil(box.y + box.height + gap + bar.height),
  });
}

// The form scrolled to its head, with the window sized so its bar sits under the TLS mode: the landing's picture,
// and the docs' new-connection.
async function head(page: Page) {
  await form(page);
  // Filling the form's foot scrolled it there.
  await page.mouse.move(640, 400);
  await page.mouse.wheel(0, -10_000);
  await settledBox(page.locator(".page-head"));
  await under(page, page.locator("wa-select", { hasText: "SSL mode" }), 28);
}

// Acme's Oracle aliases, as a DBA hands them out: production and its standby over TCPS, its reporting replica and
// staging over TCP. Four, so the list they open in drops over the whole of the wallet's field under it.
const TNSNAMES = `ERP_PROD =
  (DESCRIPTION =
    (ADDRESS = (PROTOCOL = TCPS)(HOST = ora1.acme.internal)(PORT = 2484))
    (CONNECT_DATA = (SERVICE_NAME = erppdb1.acme.internal)))

ERP_DR =
  (DESCRIPTION =
    (ADDRESS = (PROTOCOL = TCPS)(HOST = ora-dr.acme.internal)(PORT = 2484))
    (CONNECT_DATA = (SERVICE_NAME = erppdb1.acme.internal)))

ERP_REPORTING =
  (DESCRIPTION =
    (ADDRESS = (PROTOCOL = TCP)(HOST = ora2.acme.internal)(PORT = 1521))
    (CONNECT_DATA = (SERVICE_NAME = erprpt.acme.internal)))

ERP_STAGING =
  (DESCRIPTION =
    (ADDRESS = (PROTOCOL = TCP)(HOST = ora-stg.acme.internal)(PORT = 1521))
    (CONNECT_DATA = (SERVICE_NAME = erpstg.acme.internal)))
`;

// The directory the aliases are in, relative to the instance's working directory: the form prints the path it read,
// with a leading ~ taken as the machine's home, which is no picture's.
const TNS_ADMIN = "oracle/network/admin";

// A port of this machine that nothing listens on.
const REFUSED = 15432;

export const shots: Shot[] = [
  {
    // The form from its head to the TLS mode. The AI access under it names AI clients, which the site does not.
    name: "connect-form",
    viewport: { width: 1280, height: 1100 },
    scene: ({ page }) => head(page),
  },
  {
    // The same form scrolled to More options: where the password goes, and the tunnel.
    name: "connect-more",
    viewport: { width: 1280, height: 900 },
    scene: async ({ page }) => {
      await form(page);
      await below(page, more(page), page.locator(".appbar"), 24);
      await under(page, tunnel(page), 14);
    },
  },
  closeUp("connect-engines", TALL, 16, async ({ page }) => {
    await blank(page);
    return [page.locator("fieldset.engine-picker")];
  }),
  closeUp("connect-ssh", TALL, 12, async ({ page }) => {
    await form(page);
    return [tunnel(page)];
  }),
  closeUp("connect-password", TALL, 16, async ({ page }) => {
    await form(page);
    await choose(page, "Store password in", "A command");
    await fill(page, "Command", "op read op://Prod/acme-prod-eu/password");
    await unfocus(page);
    return [
      page.locator("wa-select", { hasText: "Store password in" }),
      page.locator("wa-input", { hasText: "It prints the password" }),
    ];
  }),
  closeUp("connect-kerberos", TALL, 12, async ({ page }) => {
    await blank(page, "SQL Server");
    await choose(page, "Sign in with", "Kerberos");
    await choose(page, "Credentials", "A keytab");
    await fill(page, "Principal", "svc_reporting@CORP.ACME.INTERNAL");
    await fill(page, "Keytab", "~/.config/acme/svc_reporting.keytab");
    await unfocus(page);
    return [
      page.locator("wa-select", { hasText: "Sign in with" }),
      page.locator("wa-input", { hasText: "Keytab" }),
    ];
  }),
  closeUp("connect-tls", TALL, 12, async ({ page }) => {
    await blank(page);
    await choose(page, "SSL mode", "verify-full");
    return [field(page, "SSL mode"), await reopen(page, "SSL mode")];
  }),
  // More options' head and where the password goes: the fold is cut under the select, since the tunnel and the
  // switches under it are other pictures'.
  closeUp("password-store", TALL, 16, async ({ page }) => {
    await form(page);
    return [more(page).locator("[part~='header']").first(), field(page, "Store password in")];
  }),
  newConnection(),
  {
    // acme-staging reached through a forward on this machine that is not up: the port refuses at once, in the same
    // words on any machine, which a name to look up would not. PostgreSQL's driver tries the port twice, with TLS
    // and without.
    name: "connect-failed",
    viewport: { width: 960, height: 900 },
    config: (config) => ({
      ...config,
      connections: config.connections.map((c) =>
        c.name === "acme-staging" ? { ...c, host: "127.0.0.1", port: REFUSED } : c,
      ),
    }),
    clip: (page) => savedCard(page, "acme-staging"),
    margin: 16,
    scene: async ({ page }) => {
      await page.goto("/connect");
      const card = savedCard(page, "acme-staging");
      await card.getByRole("button", { name: "Connect", exact: true }).click();
      await card.getByRole("button", { name: "Edit the connection" }).waitFor();
      await unfocus(page);
    },
  },
  // From the host and its port to the switch, the fields between them included: what was typed, and what it did.
  closeUp("pg-pooler", TALL, 16, async ({ page }) => {
    await blank(page, "PostgreSQL");
    await fill(page, "Name", "acme-supabase");
    await fill(page, "Host", "aws-0-eu-west-1.pooler.supabase.com");
    await page.getByRole("spinbutton", { name: "Port" }).fill("6543");
    await fill(page, "Database", "postgres");
    await fill(page, "Username", "postgres.qdfbnwmkxtrhzvlaopce");
    await password(page).fill("not-a-real-password");
    await moreOptions(page);
    const pooler = page.getByRole("switch", { name: /^Through a connection pooler/ });
    await page.getByText("On: the host is Supabase's pooler on port 6543").waitFor();
    await unfocus(page);
    return [field(page, "Host"), field(page, "Port"), page.locator("wa-switch", { has: pooler })];
  }),
  // The engine picked down to the file's field. Browse… beside it is the desktop app's alone: a browser draws none.
  closeUp("connect-sqlite", TALL, 16, async ({ page }) => {
    await blank(page, "SQLite");
    await fill(page, "Name", "edge-cache");
    await fill(page, "Database file", "/var/lib/acme/edge-cache.sqlite3");
    await unfocus(page);
    return [page.locator("fieldset.engine-picker"), page.locator(".file-field").locator("..")];
  }),
  // From Connect by to the TLS mode an alias picked sets, with the aliases' list open again over the wallet's field.
  closeUp("connect-oracle-tns", TALL, 16, async ({ page, app }) => {
    mkdirSync(join(app.dir, TNS_ADMIN), { recursive: true });
    writeFileSync(join(app.dir, TNS_ADMIN, "tnsnames.ora"), TNSNAMES);
    await blank(page, "Oracle");
    await choose(page, "Connect by", "A TNS alias");
    await fill(page, "tnsnames.ora directory", TNS_ADMIN);
    await page.getByText(`Read from ${TNS_ADMIN}/tnsnames.ora.`).waitFor();
    await page.getByRole("combobox", { name: "Alias", exact: true }).click();
    await page.getByRole("option", { name: /^ERP_PROD/ }).click();
    await fill(page, "Username", "erp_app");
    await password(page).fill("not-a-real-password");
    await expect(page.getByRole("combobox", { name: "TLS", exact: true })).toHaveValue("verify");
    return [field(page, "Connect by"), await reopen(page, "Alias"), field(page, "TLS")];
  }),
  // From the region to the endpoint, left empty for AWS's own, whose host its placeholder names.
  closeUp("connect-dynamodb", TALL, 16, async ({ page }) => {
    await blank(page, "DynamoDB");
    await fill(page, "Name", "probe-results");
    await fill(page, "Region", "eu-west-1");
    await fill(page, "Access key ID", "AKIAIOSFODNN7EXAMPLE");
    await page.getByLabel("Secret access key").fill("wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY");
    await unfocus(page);
    return [field(page, "Region"), field(page, "Endpoint host")];
  }),
];

// The form from its head to its bar, as connect-form frames it, cut to the form's column: the bar is as wide as the
// column, and the clip starts as far over the head as the column's fields are in from its sides.
function newConnection(): Shot {
  const shot: Shot = {
    name: "new-connection",
    viewport: { width: 1280, height: 1100 },
    scene: async ({ page }) => {
      await head(page);
      const top = await settledBox(page.locator(".page-head"));
      const bar = await settledBox(page.locator(".form-bar"));
      const y = Math.floor(top.y - 24);
      shot.clip = { x: bar.x, y, width: bar.width, height: Math.ceil(bar.y + bar.height) - y };
    },
  };
  return shot;
}
