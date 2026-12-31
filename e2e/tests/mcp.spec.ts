import { writeFileSync } from "node:fs";

import { expect, test, type Page } from "@playwright/test";

import {
  configPort,
  databaseURL,
  managedConfigPath,
  mcpURL,
  savedConnectionName,
} from "../playwright.config";
import { configFile, currentSettings, keyringFile, more, putSettings } from "./config";
import {
  connectionMenu,
  connectSaved,
  flip,
  moreOptions,
  openDialog,
  postgres,
  postgresIn,
  savedCard,
  toast,
  toastGone,
} from "./helpers";
import { callTool, desktopEntry, mcpToken, startBridge, toolResult, type ToolResult } from "./mcp";

/** tool calls one of the MCP server's tools as an AI client that takes a URL does. */
async function tool(page: Page, name: string, args: object = {}): Promise<ToolResult> {
  const response = await callTool(page, name, args);
  expect(response.status()).toBe(200);
  return toolResult((await response.json()).result);
}

function saved() {
  return configFile().connections?.find((c) => c.name === savedConnectionName);
}

/** offer saves the connection writable, with an access for AI clients. */
async function offer(page: Page, mcpAccess: string) {
  const rpc = "/dbselect.v1.ConfigService/";
  const got = await page.request.post(rpc + "GetSavedConnection", {
    data: { name: savedConnectionName },
  });
  const { connection } = await got.json();
  await page.request.post(rpc + "UpdateSavedConnection", {
    data: { name: savedConnectionName, connection: { ...connection, readOnly: false, mcpAccess } },
  });
}

/** access is a saved connection's row on the AI clients page, which holds its levels as radios. */
function access(page: Page, name: string) {
  return page
    .getByRole("list", { name: "AI access of each saved connection" })
    .getByRole("listitem")
    .filter({ has: page.getByText(name, { exact: true }) });
}

/**
 * stepStatus is what one of the AI clients page's three steps says is true of it now, at its head's far side: the
 * step's first status, since its body says a wait as one too.
 */
function stepStatus(page: Page, step: 1 | 2 | 3) {
  return page
    .getByRole("region", { name: new RegExp(`^Step ${step}:`) })
    .getByRole("status")
    .first();
}

/** reset puts the saved connection back as the server started with it: writable, and off for AI clients. */
async function reset(page: Page) {
  await offer(page, "MCP_ACCESS_UNSPECIFIED");
}

test.beforeEach(async ({ page }) => {
  await reset(page);
});
test.afterEach(async ({ page }) => {
  await reset(page);
});

test("an AI client sees a connection once the AI clients page turns it on, and cannot write through read-only", async ({
  page,
}) => {
  expect((await tool(page, "list_connections")).output.connections).toEqual([]);
  const hidden = await tool(page, "query", { connection: savedConnectionName, sql: "SELECT 1" });
  expect(hidden.failed).toBe(true);
  expect(hidden.text).toContain("is turned on for AI access");

  // The page is three steps: the server, what it may reach, and what each client is given, a tab a client.
  await page.goto("/settings/mcp");
  const token = await mcpToken(page);
  expect(token.length).toBeGreaterThanOrEqual(32);
  await expect(stepStatus(page, 1)).toHaveText(`Serving on ${new URL(mcpURL).host}`);
  await expect(stepStatus(page, 3)).toHaveText("token required");
  await expect(page.getByRole("tab", { name: "Claude Code" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await expect(page.getByRole("textbox", { name: "Add it to Claude Code" })).toHaveValue(
    `claude mcp add --transport http dbselect ${mcpURL} --header "Authorization: Bearer ${token}"`,
  );
  await expect(page.getByRole("textbox", { name: "Token", exact: true })).toHaveValue(token);
  await expect(page.getByText("It sends the token with each call.")).toBeVisible();
  await page.getByRole("tab", { name: "Other clients" }).click();
  await expect(page.getByRole("textbox", { name: "Server URL" })).toHaveValue(mcpURL);

  const row = access(page, savedConnectionName);
  await expect(row.getByRole("radio", { name: "Off" })).toBeChecked();
  await expect(stepStatus(page, 2)).toHaveText("none on");
  await row.getByRole("radio", { name: "Read-only" }).click();
  await expect(toast(page, `AI access to ${savedConnectionName}: Read-only`)).toBeVisible();
  await expect(row.getByRole("radio", { name: "Read-only" })).toBeChecked();
  await expect(stepStatus(page, 2)).toHaveText(/^1 of \d+ on$/);
  await expect(page.getByText(`What tables does ${savedConnectionName} have?`)).toBeVisible();
  // The entry was read whole and saved whole: its URL still holds its password.
  expect(saved()).toMatchObject({ mcp: "readOnly", url: databaseURL });

  const listed = await tool(page, "list_connections");
  expect(listed.output.connections).toEqual([
    { name: savedConnectionName, engine: "postgresql", access: "read-only" },
  ]);
  expect(listed.text).not.toContain(new URL(databaseURL).password);

  const tables = await tool(page, "list_tables", {
    connection: savedConnectionName,
    schema: "e2e",
  });
  expect(tables.output.schemas[0].tables.map((t: { name: string }) => t.name)).toContain(
    "customers",
  );
  const described = await tool(page, "describe_table", {
    connection: savedConnectionName,
    schema: "e2e",
    table: "customers",
  });
  expect(described.output.primary_key).toEqual(["id"]);
  const diagram = await tool(page, "schema_diagram", {
    connection: savedConnectionName,
    schema: "e2e",
    tables: ["customers"],
  });
  expect(diagram.failed, diagram.text).toBe(false);
  expect(diagram.output.text).toMatch(/erDiagram\n {2}customers \{\n[^}]*\bid PK\n/);

  const rows = await tool(page, "query", {
    connection: savedConnectionName,
    sql: "SELECT id, name, active FROM e2e.customers ORDER BY id",
    max_rows: 2,
  });
  expect(rows.output.results).toHaveLength(1);
  expect(rows.output.results[0]).toMatchObject({ statement: 1, row_count: 120, truncated: true });
  expect(rows.output.results[0].rows).toHaveLength(2);
  expect(rows.output.results[0].rows[0][0]).toBe(1);

  // A statement and its count stop at the row limit, and the note says where its owner raises it.
  const many = await tool(page, "query", {
    connection: savedConnectionName,
    sql: "SELECT generate_series(1, 100000000)",
    max_rows: 1,
  });
  expect(many.output.results[0]).toMatchObject({
    row_count: 10000,
    row_count_capped: true,
    truncated: true,
  });
  expect(many.output.results[0].note).toContain('General, "Rows kept from a query" (maxQueryRows');

  const write = await tool(page, "query", {
    connection: savedConnectionName,
    sql: "DELETE FROM e2e.customers",
  });
  expect(write.failed).toBe(true);
  expect(write.text).toContain("read-only transaction");
  const execute = await tool(page, "execute", {
    connection: savedConnectionName,
    sql: "DELETE FROM e2e.customers",
  });
  expect(execute.failed).toBe(true);
  expect(execute.text).toContain("read-only for AI clients");

  await page.goto("/connect");
  await expect(savedCard(page, savedConnectionName).getByText("AI read-only")).toBeVisible();

  // The test database's login is a superuser, which read-only does not hold.
  await connectSaved(page, savedConnectionName);
  await expect(page.getByText("AI read-only: privileged login", { exact: true })).toBeVisible();
});

test("a save that fails leaves the row at the access that is saved", async ({ page }) => {
  await page.goto("/settings/mcp");
  const row = access(page, savedConnectionName);
  await expect(row.getByRole("radio", { name: "Off" })).toBeChecked();
  await page.route("**/dbselect.v1.ConfigService/UpdateSavedConnection", (route) => route.abort());
  await row.getByRole("radio", { name: "Read and write" }).click();
  await expect(row.getByText("AI access was not changed")).toBeVisible();
  await expect(row.getByRole("radio", { name: "Off" })).toBeChecked();
  await expect(row.getByRole("radio", { name: "Read and write" })).not.toBeChecked();
  expect(saved()?.mcp).toBeUndefined();
});

test("the connection form gives read and write, and a read-only connection takes it back", async ({
  page,
}) => {
  // The form's AI access is a row of radios, drawn as buttons.
  const level = (name: string) => page.getByRole("radio", { name, exact: true });
  await page.goto("/connect");
  await more(page, savedConnectionName, "Edit");
  await expect(level("Off")).toBeChecked();
  await level("Read and write").click();
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(toast(page, `Saved ${savedConnectionName}`)).toBeVisible();
  expect(saved()).toMatchObject({ mcp: "readWrite" });
  await expect(savedCard(page, savedConnectionName).getByText("AI read and write")).toBeVisible();

  // A schema of its own: the other projects' specs read e2e while this runs.
  const done = await tool(page, "execute", {
    connection: savedConnectionName,
    sql: "DROP SCHEMA IF EXISTS e2e_mcp CASCADE; CREATE SCHEMA e2e_mcp; CREATE TABLE e2e_mcp.made (v int); INSERT INTO e2e_mcp.made VALUES (1), (2); SELECT sum(v) FROM e2e_mcp.made; DROP SCHEMA e2e_mcp CASCADE",
  });
  expect(done.failed).toBe(false);
  expect(done.output.results).toHaveLength(6);
  expect(done.output.results[3]).toMatchObject({
    statement: 4,
    command: "INSERT 0 2",
    rows_affected: 2,
  });
  expect(done.output.results[4].rows).toEqual([[3]]);
  // query reads on the same connection and still cannot write.
  const write = await tool(page, "query", {
    connection: savedConnectionName,
    sql: "CREATE SCHEMA e2e_mcp",
  });
  expect(write.failed).toBe(true);

  await more(page, savedConnectionName, "Edit");
  await expect(level("Read and write")).toBeChecked();
  await moreOptions(page);
  await flip(page, "Read-only");
  await expect(level("Read-only")).toBeChecked();
  await expect(level("Read and write")).toBeDisabled();
  await toastGone(page, `Saved ${savedConnectionName}`);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(toast(page, `Saved ${savedConnectionName}`)).toBeVisible();
  expect(saved()).toMatchObject({ mcp: "readOnly", readOnly: true });

  const refused = await tool(page, "execute", {
    connection: savedConnectionName,
    sql: "CREATE SCHEMA e2e_mcp",
  });
  expect(refused.failed).toBe(true);
  expect(refused.text).toContain("read-only for AI clients");
});

test("each write an AI client asks for waits in the window until it is approved or refused", async ({
  page,
}) => {
  const table = "approve_e2e";
  await postgres(`DROP TABLE IF EXISTS ${table}`);
  const exists = async () =>
    (await postgres(`SELECT to_regclass('${table}') IS NOT NULL AS made`))[0]?.made;
  await page.goto("/settings/mcp");
  await access(page, savedConnectionName)
    .getByRole("radio", { name: "Approve each write" })
    .click();
  await expect(
    toast(page, `AI access to ${savedConnectionName}: Approve each write`),
  ).toBeVisible();
  expect(saved()).toMatchObject({ mcp: "approveWrites" });
  const entry = await desktopEntry(page);
  const [one, two] = [await startBridge(entry), await startBridge(entry)];
  const execute = (client: typeof one, sql: string) =>
    client.tool("execute", { connection: savedConnectionName, sql });

  // A read asks nobody, and a write sent as a read is refused by the database.
  const read = await one.tool("query", { connection: savedConnectionName, sql: "SELECT 41 + 1" });
  expect(read.failed, read.text).toBe(false);
  const hidden = await one.tool("query", {
    connection: savedConnectionName,
    sql: `CREATE TABLE ${table} (id int)`,
  });
  expect(hidden.failed).toBe(true);
  const notice = page.getByRole("complementary", { name: "AI writes" });
  await expect(notice).toHaveCount(0);

  // An arrival opens nothing and takes no focus: what is typed goes on where it was.
  const server = page.getByRole("tab", { name: "Claude Desktop" });
  await server.focus();
  const sql = `CREATE TABLE ${table} (id int);\nINSERT INTO ${table} VALUES (1), (2) -- \u202eboth`;
  const refused = execute(one, sql);
  await expect(notice).toContainText("AI write waiting");
  await expect(notice).toContainText(`e2e asks to write on ${savedConnectionName}`);
  await expect(server).toBeFocused();
  await expect(page).toHaveTitle(/^\(1\) /);
  await expect(page.getByRole("button", { name: "1 AI write waiting" })).toBeVisible();
  const dialog = openDialog(page, "AI writes");
  await expect(dialog).toHaveCount(0);

  await notice.getByRole("button", { name: "Review" }).click();
  const text = dialog.getByLabel("What will run");
  await expect(text).toHaveText(
    `CREATE TABLE ${table} (id int);\nINSERT INTO ${table} VALUES (1), (2) -- U+202Eboth`,
  );
  await expect(dialog.getByText("This text holds characters that do not show")).toBeVisible();
  // Approve waits for a moment after the request comes into view, and no key is bound to it.
  const approve = dialog.getByRole("button", { name: "Approve and run" });
  await expect(approve).toBeDisabled();
  await expect(approve).toBeEnabled();
  await expect(dialog.locator("wa-button", { hasText: "Close" })).toBeFocused();
  expect(await exists()).toBe(false);
  await dialog.getByRole("textbox", { name: /^Reason/ }).fill("use another name");
  await dialog.getByRole("button", { name: "Refuse", exact: true }).click();
  const told = await refused;
  expect(told.failed).toBe(true);
  expect(told.text).toContain(`Nothing ran on "${savedConnectionName}"`);
  expect(told.text).toContain("They said: use another name");
  await expect(dialog.getByText(/You refused it at .*use another name/)).toBeVisible();
  expect(await exists()).toBe(false);

  // The same text again is another request, and another client's waits beside it.
  const approved = execute(one, sql);
  const list = dialog.getByRole("list", { name: "Waiting AI writes" });
  await expect(list.getByRole("listitem")).toHaveCount(1);
  const other = execute(two, `DROP TABLE ${table}`).catch(() => undefined);
  await expect(list.getByRole("listitem")).toHaveCount(2);
  await dialog.getByRole("button", { name: "Next waiting (2)" }).click();
  await expect(text).toContainText("INSERT INTO");
  await approve.click();
  const ran = await approved;
  expect(ran.failed, ran.text).toBe(false);
  expect(ran.output.results).toMatchObject([
    { statement: 1, command: "CREATE TABLE" },
    { statement: 2, command: "INSERT 0 2", rows_affected: 2 },
  ]);
  await expect(dialog.getByRole("list", { name: "What each statement did" })).toContainText(
    "INSERT 0 2",
  );
  expect(await exists()).toBe(true);

  // The other still waits, and goes with its client.
  await expect(list.getByRole("listitem")).toHaveCount(1);
  await two.leave();
  await other;
  await expect(list).toHaveCount(0);
  await dialog.getByRole("tab", { name: /^Decided/ }).click();
  const record = dialog.locator("wa-details");
  await expect(record).toHaveCount(3);
  await expect(record.nth(0)).toContainText("withdrawn");
  await expect(record.nth(1)).toContainText("ran");
  await expect(record.nth(2)).toContainText("refused");
  await record.nth(1).click();
  await expect(record.nth(1)).toContainText("It ran, and e2e was sent the result.");
  expect(await exists()).toBe(true);
  await one.leave();
  await postgres(`DROP TABLE ${table}`);
});

test("Claude Desktop's command reaches the app through the bridge, which stays up without it", async ({
  page,
}, testInfo) => {
  await offer(page, "MCP_ACCESS_READ_ONLY");
  await page.goto("/settings/mcp");
  const entry = await desktopEntry(page);
  expect(entry.command).toMatch(/[\\/]bin[\\/]dbselect-dev$/);
  expect(entry).toEqual({ command: entry.command, args: ["mcp", "-config", managedConfigPath] });

  const bridge = await startBridge(entry);
  const tools = [
    "compare_schemas",
    "create_chart",
    "create_dashboard",
    "describe_table",
    "dump_database",
    "execute",
    "list_charts",
    "list_connections",
    "list_dashboards",
    "list_dependencies",
    "list_saved_queries",
    "list_tables",
    "query",
    "schema_diagram",
    "update_chart",
    "update_dashboard",
  ];
  expect(await bridge.tools()).toEqual(tools);
  const listed = await bridge.tool("list_connections");
  expect(listed.output.connections).toMatchObject([
    { name: savedConnectionName, engine: "postgresql", access: "read-only" },
  ]);
  const read = await bridge.tool("query", {
    connection: savedConnectionName,
    sql: "SELECT 41 + 1",
  });
  expect(read.failed).toBe(false);
  expect(read.text).toContain("42");
  const write = await bridge.tool("execute", {
    connection: savedConnectionName,
    sql: "CREATE TABLE bridge_e2e (id int)",
  });
  expect(write.failed).toBe(true);
  const chart = await bridge.tool("create_chart", {
    connection: savedConnectionName,
    title: "Through the bridge",
    sql: "SELECT 1 AS x, 2 AS y",
    type: "bar",
    x: "x",
    y: ["y"],
  });
  expect(chart.failed, chart.text).toBe(false);
  expect(chart.output.where).toContain('"Through the bridge" is ready in dbSelect');
  expect(await bridge.leave()).toBe(0);

  const nowhere = testInfo.outputPath("nowhere.json");
  writeFileSync(nowhere, JSON.stringify({ mcpEnabled: true, mcpListenAddr: "127.0.0.1:9" }));
  const early = await startBridge({ ...entry, args: ["mcp", "-config", nowhere] });
  expect(await early.tools()).toEqual(tools);
  expect(await early.tool("list_connections")).toMatchObject({
    failed: true,
    text: "dbSelect is not running at http://127.0.0.1:9. Open dbSelect, then try again.",
  });
  expect(await early.leave()).toBe(0);

  const off = testInfo.outputPath("off.json");
  writeFileSync(off, JSON.stringify({}));
  const unserved = await startBridge({ ...entry, args: ["mcp", "-config", off] });
  expect(await unserved.tool("list_connections")).toMatchObject({
    failed: true,
    text: "dbSelect's MCP server is off: turn it on in dbSelect's settings, under AI clients.",
  });
  expect(await unserved.leave()).toBe(0);
});

test("the AI clients page turns the token off, regenerates it, and turns the server off, each as it is set", async ({
  page,
}) => {
  const ping = async (token: string) =>
    (
      await page.request.post(mcpURL, {
        headers: {
          Accept: "application/json, text/event-stream",
          Authorization: `Bearer ${token}`,
        },
        data: { jsonrpc: "2.0", id: 1, method: "tools/call", params: { name: "list_connections" } },
        failOnStatusCode: false,
      })
    ).status();
  const shownToken = page.getByRole("textbox", { name: "Token", exact: true });
  const first = await mcpToken(page);
  await page.goto("/settings/mcp");
  const required = page.getByRole("switch", { name: "Require the token" });
  await expect(required).toBeChecked();
  await expect(stepStatus(page, 3)).toHaveText("token required");
  expect(await ping("")).toBe(401);

  try {
    // A switch of the server is saved as it is flipped: there is no Save.
    await flip(page, "Require the token");
    await expect(toast(page, "The token is no longer required")).toBeVisible();
    await expect(required).not.toBeChecked();
    expect(configFile()).toMatchObject({ mcpAuth: false });
    expect(await ping("")).toBe(200);
    await expect(page.getByText("Every program on this machine can call it.")).toBeVisible();
    await expect(stepStatus(page, 3)).toHaveText("no token");
    await expect(shownToken).toHaveCount(0);

    await flip(page, "Require the token");
    await expect(toast(page, "The token is required")).toBeVisible();
    await expect(shownToken).toHaveValue(first);

    // Regenerate asks first, and Cancel changes nothing.
    await page.getByRole("button", { name: "Regenerate the token" }).click();
    const asked = openDialog(page, "Regenerate the token?");
    await asked.getByRole("button", { name: "Cancel" }).click();
    await expect(asked).toHaveCount(0);
    expect(await mcpToken(page)).toBe(first);
    await page.getByRole("button", { name: "Regenerate the token" }).click();
    await asked.getByRole("button", { name: "Regenerate", exact: true }).click();
    await expect(toast(page, "A new token is in use. Give it to each AI client.")).toBeVisible();
    // The page takes no key until the dialog has closed.
    await expect(asked).toHaveCount(0);
    const second = await mcpToken(page);
    expect(second).not.toBe(first);
    await expect(shownToken).toHaveValue(second);
    expect(configFile()).toMatchObject({ mcpToken: second });
    expect(await ping(first)).toBe(401);
    expect(await ping(second)).toBe(200);

    await flip(page, "MCP server");
    await expect(toast(page, "The MCP server is off")).toBeVisible();
    await expect(stepStatus(page, 1)).toHaveText("Off");
    await expect(page.getByText("Turn the MCP server on in step 1")).toBeVisible();
    await expect(page.getByRole("tab", { name: "Claude Code" })).toHaveCount(0);
    await expect(ping(second)).rejects.toThrow();
  } finally {
    await putSettings(page, { ...(await currentSettings(page)), mcpEnabled: true, mcpAuth: true });
  }
  expect(await ping(await mcpToken(page))).toBe(200);
});

test("the MCP server's address is this machine's, and a taken port is said on the page", async ({
  page,
}) => {
  await page.goto("/settings/mcp");
  const address = page.getByRole("textbox", { name: "Listen address" });
  const apply = page.getByRole("button", { name: "Apply", exact: true });
  await expect(address).toHaveValue(new URL(mcpURL).host);
  await expect(apply).toBeDisabled();

  // The address is applied by its own button, and what the config's rules refuse is said under its field.
  await address.fill("0.0.0.0:0");
  await apply.click();
  await expect(page.getByText(`mcpListenAddr "0.0.0.0:0" is not this machine's own`)).toBeVisible();

  // The app's own -ui port is taken: by the app.
  await address.fill(`localhost:${configPort}`);
  await apply.click();
  await expect(page.getByText("The MCP server cannot listen")).toBeVisible();
  await expect(page.getByText("address already in use")).toBeVisible();
  await expect(stepStatus(page, 1)).toHaveText("Cannot listen");
  await expect(page.getByRole("heading", { name: "The server is not listening" })).toBeVisible();

  await address.fill(new URL(mcpURL).host);
  await address.press("Enter");
  await expect(page.getByText("The MCP server cannot listen")).toHaveCount(0);
  await expect(stepStatus(page, 1)).toHaveText(`Serving on ${new URL(mcpURL).host}`);
  await page.getByRole("tab", { name: "Other clients" }).click();
  await expect(page.getByRole("textbox", { name: "Server URL" })).toHaveValue(mcpURL);
});

test("a read-only login made from the workspace is what an AI client signs in as", async ({
  page,
}) => {
  const name = "e2e-ai-login";
  const login = "dbselect_ai_e2e";
  const url = new URL(databaseURL);
  // The server's own postgres database, where no spec makes a schema: the script grants on each schema it lists,
  // and a schema another spec dropped before it ran failed it.
  const database = "postgres";
  const drop = () =>
    postgresIn(
      database,
      `DO $$ BEGIN IF EXISTS (SELECT FROM pg_roles WHERE rolname = '${login}') THEN DROP OWNED BY ${login}; DROP ROLE ${login}; END IF; END $$`,
    );
  const rpc = "/dbselect.v1.ConfigService/";
  await page.request.post(rpc + "DeleteSavedConnection", { data: { name } });
  await drop();
  try {
    const created = await page.request.post(rpc + "CreateSavedConnection", {
      data: {
        connection: {
          name,
          fields: {
            engine: "ENGINE_POSTGRESQL",
            server: {
              host: url.hostname,
              port: Number(url.port),
              database,
              username: url.username,
              password: url.password,
              tlsMode: "disable",
            },
          },
        },
      },
    });
    expect(created.status()).toBe(200);
    await connectSaved(page, name);

    await connectionMenu(page, /Read-only login for AI clients/);
    const dialog = openDialog(page, "Read-only login for AI clients");
    await expect(dialog.getByRole("radio", { name: "Read-only" })).toBeChecked();
    await dialog.getByRole("textbox", { name: "Login" }).fill(login);
    const password = await dialog.getByRole("textbox", { name: "Password" }).inputValue();
    expect(password).toMatch(/^[A-Za-z0-9]{24}$/);
    await dialog.getByRole("button", { name: "Open the script" }).click();
    await expect(toast(page, `Run the script, then AI clients sign in as ${login}`)).toBeVisible();
    const editor = page.locator(".cm-content");
    await expect(editor).toContainText(`CREATE ROLE "${login}" LOGIN PASSWORD '${password}';`);
    // Run all, never a click in the editor: the script fills the tab as it opens, and a click then left a
    // selection from the click to a later line, which Run all runs alone.
    await page.getByRole("button", { name: "Run all" }).click();
    // The script grants schema by schema after it makes the role: it is waited for to its end, since a grant
    // still running when the role is dropped below leaves the role something that depends on it.
    await expect(page.locator(".query-status")).toContainText(/\d+ statements in/);
    await expect
      .poll(() => postgres(`SELECT rolname FROM pg_roles WHERE rolname = '${login}'`))
      .toHaveLength(1);

    const entry = configFile().connections?.find((c) => c.name === name);
    expect(entry).toMatchObject({
      mcp: "readOnly",
      mcpLogin: { username: login, passwordStore: "keyring" },
    });
    expect(JSON.stringify(entry)).not.toContain(password);
    expect(Object.values(keyringFile())).toContain(password);

    const who = await tool(page, "query", { connection: name, sql: "SELECT current_user AS who" });
    expect(who.failed).toBe(false);
    expect(who.output.results[0].rows).toEqual([[login]]);
  } finally {
    await page.request.post(rpc + "DeleteSavedConnection", { data: { name } });
    await drop();
  }
});
