import { copyFileSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { type Locator, type Page, expect, test } from "@playwright/test";

import {
  connect,
  expectAccessible,
  flip,
  openDialog,
  openFiles,
  openTable,
  runQuery,
  savedCard,
} from "./helpers";
import { zipped } from "./zipped";

/** Value is a cell: a text, a number, a number with the date format, an error, or nothing. */
type Value = string | number | { date: number } | { error: string } | null;

function sheet(rows: Record<number, Value[]>): string {
  const drawn = Object.entries(rows).map(([n, cells]) => {
    const written = cells.map((v, i) => {
      const at = `r="${String.fromCharCode(65 + i)}${n}"`;
      if (v === null) return "";
      if (typeof v === "string") return `<c ${at} t="inlineStr"><is><t>${v}</t></is></c>`;
      if (typeof v === "number") return `<c ${at}><v>${v}</v></c>`;
      if ("date" in v) return `<c ${at} s="1"><v>${v.date}</v></c>`;
      return `<c ${at} t="e"><v>${v.error}</v></c>`;
    });
    return `<row r="${n}">${written.join("")}</row>`;
  });
  return `<worksheet><sheetData>${drawn.join("")}</sheetData></worksheet>`;
}

const kinds = "http://schemas.openxmlformats.org/officeDocument/2006/relationships";

/** workbook is one of sheets by their names, the second of them the one shown last. */
function workbook(sheets: Record<string, string>, names = ""): Buffer {
  const all = Object.entries(sheets);
  const parts: Record<string, string> = {
    "_rels/.rels": `<Relationships><Relationship Id="r1" Type="${kinds}/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
    "xl/workbook.xml": `<workbook><bookViews><workbookView activeTab="${all.length > 1 ? 1 : 0}"/></bookViews><sheets>${all
      .map(([name], i) => `<sheet name="${name}" sheetId="${i + 1}" r:id="r${i + 1}"/>`)
      .join("")}</sheets><definedNames>${names}</definedNames></workbook>`,
    "xl/_rels/workbook.xml.rels": `<Relationships>${all
      .map(
        (_, i) => `<Relationship Id="r${i + 1}" Type="${kinds}/worksheet" Target="s${i + 1}.xml"/>`,
      )
      .join(
        "",
      )}<Relationship Id="r99" Type="${kinds}/styles" Target="styles.xml"/></Relationships>`,
    "xl/styles.xml": `<styleSheet><cellXfs><xf numFmtId="0"/><xf numFmtId="14"/></cellXfs></styleSheet>`,
  };
  all.forEach(([, text], i) => (parts[`xl/s${i + 1}.xml`] = text));
  return zipped(parts);
}

function dataFiles(folder: string, files: Record<string, string | Buffer>): string[] {
  mkdirSync(folder, { recursive: true });
  return Object.entries(files).map(([name, data]) => {
    writeFileSync(`${folder}/${name}`, data);
    return `${folder}/${name}`;
  });
}

const orders = workbook(
  {
    Q1: sheet({ 1: ["id", "customer"], 2: [1, "Ann"], 3: [2, "Bob"] }),
    Q2: sheet({
      1: ["Orders of the second quarter"],
      3: ["id", "customer", "shipped", "total"],
      4: [3, "Ann", { date: 45352 }, 19.5],
      5: [4, "Cy", { date: 45353 }, { error: "#N/A" }],
      9: [5, "Bob", "3/13/2024", 7],
    }),
  },
  `<definedName name="Last_one">Q2!$A$9:$B$9</definedName>`,
);

const people = JSON.stringify({
  took: 3,
  errors: ["none"],
  data: {
    items: [
      { name: "Ann", address: { city: "Paris", zip: "75001" } },
      { name: "Bob", address: { city: "Oslo" }, vip: true },
      { name: "Cy", big: 12345678901234567890123n.toString() },
    ],
  },
});

/** dbf is a dBASE III file of a text and a number a record, one of them marked deleted, and its encoding not stated. */
function dbf(records: { deleted?: boolean; name: Buffer; n: string }[]): Buffer {
  const head = Buffer.alloc(97);
  head[0] = 0x03;
  head.set([124, 3, 1], 1);
  head.writeUInt32LE(records.length, 4);
  head.writeUInt16LE(97, 8);
  head.writeUInt16LE(16, 10);
  head.write("NAME", 32);
  head.write("C", 43);
  head[48] = 10;
  head.write("AMOUNT", 64);
  head.write("N", 75);
  head[80] = 5;
  head[96] = 0x0d;
  const rows = records.map(({ deleted, name, n }) =>
    Buffer.concat([
      Buffer.from(deleted ? "*" : " "),
      name,
      Buffer.from(" ".repeat(10 - name.length) + n.padStart(5)),
    ]),
  );
  return Buffer.concat([head, ...rows, Buffer.from([0x1a])]);
}

const customers = dbf([
  { name: Buffer.from([0x5a, 0x6f, 0x89]), n: "12" },
  { name: Buffer.from("Gone"), n: "7", deleted: true },
  { name: Buffer.from("Bob"), n: "*****" },
]);

const range = (page: Page) => page.locator(".pager-range");
/** readAs is the chip that says how a file is read, where the pane has no room for one a part. */
const readAs = (page: Page) => page.locator(".file-facts-short");
const cell = (page: Page, text: string): Locator =>
  page.getByRole("gridcell", { name: text, exact: true });

test("a workbook's sheets are tables, read by range and header, and joined to a CSV file", async ({
  page,
}, testInfo) => {
  const paths = dataFiles(testInfo.outputPath("files"), {
    "orders.xlsx": orders,
    "cities.csv": "name,city\nAnn,Paris\nBob,Oslo\n",
  });
  await page.goto("/connect");
  await openFiles(page, paths);

  // It opens at the sheet Excel showed last, by the sheet's own row numbers, under a title.
  await expect(page.getByRole("heading", { name: "orders_Q2" })).toBeVisible();
  await expect(range(page)).toHaveText("1–3 of 3");
  await expect(cell(page, "2024-03-01")).toBeVisible();
  await expect(cell(page, "#N/A")).toBeVisible();
  await expect(cell(page, "9")).toBeVisible();
  await expect(page.locator(".file-facts")).toContainText("Q2, sheet 2 of 2");
  await expect(page.locator(".file-facts")).toContainText("header row 3");
  await expect(page.getByRole("treeitem", { name: /^orders.xlsx/ })).toBeVisible();

  const go = page.getByRole("spinbutton", { name: "Go to row" });
  await go.fill("7");
  await go.press("Enter");
  await expect(page.getByText("No row here is number 7.")).toBeVisible();

  await page.getByRole("tab", { name: /^Problems/ }).click();
  await expect(page.getByRole("heading", { name: "Dates Excel did not read" })).toBeVisible();
  await expect(page.getByLabel("Row 9, shipped as the file has it")).toHaveText("3/13/2024");
  await page.getByRole("button", { name: "Go to row 9" }).click();
  await expect(page.locator(".pg-row-found").first()).toBeVisible();

  // A named range of it, then what was detected again.
  await readAs(page).click();
  const dialog = openDialog(page, "Read Q2 of orders.xlsx as");
  await dialog.getByRole("button", { name: "Make row 4 the header" }).click();
  await expect(dialog.getByRole("spinbutton", { name: "Header starts at row" })).toHaveValue("4");
  await dialog.getByRole("radio", { name: "No header row" }).click();
  await dialog.getByRole("radio", { name: "A range" }).click();
  const cells = dialog.getByRole("textbox", { name: "Cells" });
  await cells.fill("B3:H");
  await expect(dialog.getByText("B3:H is not a range.")).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Read again" })).toBeDisabled();
  await cells.fill("Last_one");
  await dialog.getByRole("button", { name: "Read again" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(range(page)).toHaveText("1–1 of 1");
  await expect(page.getByRole("columnheader", { name: /column_2/ })).toBeVisible();
  await readAs(page).click();
  await dialog.getByRole("button", { name: "Use what was detected" }).click();
  await dialog.getByRole("button", { name: "Read again" }).click();
  await expect(range(page)).toHaveText("1–3 of 3");

  await page.getByRole("button", { name: "New query" }).first().click();
  await runQuery(
    page,
    "SELECT o.id || ' ' || c.city AS line FROM orders_Q2 o JOIN cities c ON c.name = o.customer ORDER BY o.id",
  );
  await expect(cell(page, "3 Paris")).toBeVisible();
  await expect(cell(page, "5 Oslo")).toBeVisible();

  // Closing it closes every sheet.
  await openTable(page, "main", "cities");
  await page.getByRole("treeitem", { name: "orders_Q1", exact: true }).click();
  await expect(range(page)).toHaveText("1–2 of 2");
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name: /^Close file/ }).click();
  await expect(page.getByRole("treeitem", { name: /orders/ })).toHaveCount(0);
  await expect(page.getByRole("treeitem", { name: "cities", exact: true })).toBeVisible();
});

const actions = async (page: Page, name: RegExp) => {
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name }).click();
};

test("a range and an array inside are tables of their own, and a value is shown as the sheet does", async ({
  page,
}, testInfo) => {
  const paths = dataFiles(testInfo.outputPath("files"), {
    "orders.xlsx": orders,
    "people.json": people,
  });
  await page.goto("/connect");
  await openFiles(page, paths);
  await expect(page.getByRole("heading", { name: "orders_Q2" })).toBeVisible();

  await actions(page, /^Add a table/);
  const adding = openDialog(page, "Add a table from Q2 of orders.xlsx");
  await adding.getByRole("combobox", { name: "Names and tables on this sheet" }).click();
  await adding.getByRole("option", { name: /^Last_one/ }).click();
  await expect(adding.getByRole("textbox", { name: "Name", exact: true })).toHaveValue("Last_one");
  await expectAccessible(page, "adding a table of a range");
  await adding.getByRole("button", { name: "Add table" }).click();
  await expect(page.getByRole("heading", { name: "orders_Last_one" })).toBeVisible();
  await expect(range(page)).toHaveText("1–1 of 1");
  await actions(page, /^Remove this table/);
  await expect(page.getByRole("treeitem", { name: "orders_Last_one" })).toHaveCount(0);

  await openTable(page, "main", "orders_Q2");
  await readAs(page).click();
  const dialog = openDialog(page, "Read Q2 of orders.xlsx as");
  await flip(page, /^Show each value as the sheet does/);
  await dialog.getByRole("button", { name: "Read again" }).click();
  await expect(page.getByRole("gridcell", { name: "2024-03-01 3/1/2024" })).toBeVisible();

  await openTable(page, "main", "people");
  await actions(page, /^Add a table/);
  const array = openDialog(page, "Add a table from people.json");
  await array.getByRole("combobox", { name: "Array" }).click();
  await array.getByRole("option", { name: /^errors/ }).click();
  await array.getByRole("button", { name: "Add table" }).click();
  await expect(page.getByRole("heading", { name: "people_errors" })).toBeVisible();
  await expect(cell(page, "none")).toBeVisible();
});

test("a workbook with a password asks for it, saved in a connection too, and keeps it nowhere", async ({
  page,
}, testInfo) => {
  const locked = readFileSync("../internal/xlsxfile/testdata/agile.xlsx");
  const paths = dataFiles(testInfo.outputPath("files"), {
    "locked.xlsx": locked,
    "cities.csv": "name,city\nAnn,Paris\n",
  });
  await page.goto("/connect");
  await openFiles(page, paths);
  const asked = openDialog(page, "Password for locked.xlsx");
  const password = asked.getByLabel("Password", { exact: true });
  await password.fill("wrong");
  await asked.getByRole("button", { name: "Open", exact: true }).click();
  await expect(asked.getByText("This password does not open it.")).toBeVisible();
  await expectAccessible(page, "a workbook's password");
  await password.fill("café 7");
  await password.press("Enter");
  await expect(page.getByRole("treeitem", { name: "locked", exact: true })).toBeVisible();
  await openTable(page, "main", "locked");
  await expect(range(page)).toHaveText("1–25 of 300");

  // Read another way, its preview and its rows need no password again.
  await readAs(page).click();
  const dialog = openDialog(page, "Read locked.xlsx as");
  await dialog.getByRole("radio", { name: "A range" }).click();
  await dialog.getByRole("textbox", { name: "Cells" }).fill("A1:A9");
  await expect(dialog.getByRole("table")).toBeVisible();
  await dialog.getByRole("button", { name: "Read again" }).click();
  await expect(range(page)).toHaveText("1–8 of 8");

  const name = `locked ${testInfo.workerIndex} ${Date.now()}`;
  await page.locator(".connection-switch").click();
  await page.getByRole("menuitem", { name: "Save as a connection…" }).click();
  await page.getByRole("textbox", { name: "Name", exact: true }).fill(name);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await savedCard(page, name).getByRole("button", { name: "Connect", exact: true }).click();
  await password.fill("café 7");
  await password.press("Enter");
  await openTable(page, "main", "locked");
  await expect(range(page)).toHaveText("1–8 of 8");
  await page.goto("/connect");
  await savedCard(page, name).getByRole("button", { name: "Connect", exact: true }).click();
  await expect(password).toBeVisible();
  await asked.getByRole("button", { name: "Cancel" }).click();
  await expect(openDialog(page, "1 file not opened")).toContainText("locked.xlsx");
  await expect(page.getByRole("treeitem", { name: "cities", exact: true })).toBeAttached();
});

test("a JSON file's rows are an array inside it, and nested objects become columns", async ({
  page,
}, testInfo) => {
  const paths = dataFiles(testInfo.outputPath("files"), { "people.json": people });
  await page.goto("/connect");
  await openFiles(page, paths);
  await expect(range(page)).toHaveText("1–3 of 3");
  await expect(cell(page, '{"city":"Paris","zip":"75001"}')).toBeVisible();
  await expect(cell(page, "no field").first()).toBeVisible();

  await page.getByRole("button", { name: "1 of 2 arrays" }).click();
  const dialog = openDialog(page, "Read people.json as");
  await expect(dialog.getByRole("radio", { name: /^Each line/ })).toBeDisabled();
  await dialog.getByRole("radio", { name: "Become columns" }).click();
  await expect(dialog.getByRole("columnheader", { name: "address.city" })).toBeVisible();
  await dialog.getByRole("button", { name: "Read again" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByRole("columnheader", { name: /address\.zip/ })).toBeVisible();
  await expect(cell(page, "12345678901234567890123")).toBeVisible();
});

test("what a result exports as Excel and as JSON opens with the values it had", async ({
  page,
}, testInfo) => {
  await connect(page);
  await runQuery(
    page,
    `SELECT 7 AS n, 12.5 AS price, 9007199254740993 AS big, '007' AS code, E'a <b> & "c"\\né' AS words,
      DATE '2024-02-29' AS day, TIMESTAMP '1999-12-31 23:59:59.5' AS at, TIME '18:30:00' AS clock, NULL::text AS none`,
  );
  await expect(page.getByText("1 row", { exact: false })).toBeVisible();
  const paths: string[] = [];
  for (const [item, name] of [
    [/^Download Excel/, "book.xlsx"],
    [/^Download JSON/, "list.json"],
  ] as const) {
    await page.getByRole("button", { name: "Export" }).click();
    const download = page.waitForEvent("download");
    await page.getByRole("menuitem", { name: item }).click();
    const path = testInfo.outputPath(name);
    await (await download).saveAs(path);
    paths.push(path);
  }
  await page.goto("/connect");
  await openFiles(page, paths);
  const values = ["7", "12.5", "9007199254740993", "007", "2024-02-29", "18:30:00"];
  for (const name of ["book", "list"]) {
    await page.getByRole("treeitem", { name, exact: true }).click();
    await expect(page.getByRole("heading", { name, exact: true })).toBeVisible();
    await expect(range(page)).toHaveText("1–1 of 1");
    for (const value of values) {
      await expect(cell(page, value), `${value} of ${name}`).toBeVisible();
    }
  }
  // The workbook's format of the timestamp has three digits of a second.
  await page.getByRole("button", { name: "New query" }).first().click();
  await runQuery(
    page,
    `SELECT count(*) || ' the same' AS line FROM book b JOIN list l ON l.words = b.words
      WHERE b.words = 'a <b> & "c"' || char(10) || 'é' AND b.none IS NULL AND l.none IS NULL
        AND b.at = '1999-12-31 23:59:59.500' AND l.at = '1999-12-31 23:59:59.5'`,
  );
  await expect(cell(page, "1 the same")).toBeVisible();
});

test("lines that are not JSON stay as rows, and what is not opened says why", async ({
  page,
}, testInfo) => {
  const paths = dataFiles(testInfo.outputPath("files"), {
    "log.jsonl": '{"level":"info","at":1}\noops\n{"level":"warn","at":2}\n',
    "old.xls": Buffer.from([0x09, 0x04, 6, 0, 0, 0, 0x10, 0, 0, 0]),
    "notes.xlsx": zipped({ "notes.txt": "x" }),
  });
  await page.goto("/connect");
  await openFiles(page, paths);
  const left = openDialog(page, "2 files not opened");
  await expect(left).toContainText("it was written by Excel 4 or older");
  await expect(left).toContainText("it is a zip file, and no workbook is in it");
  await left.getByRole("button", { name: "Close", exact: true }).last().click();
  await expect(range(page)).toHaveText("1–3 of 3");
  await expect(cell(page, "not JSON").first()).toBeVisible();
  await expect(page.getByRole("button", { name: "1 row to check" })).toBeVisible();
});

test("an .xls and an .ods workbook open as an .xlsx does, each by its password", async ({
  page,
}, testInfo) => {
  const folder = testInfo.outputPath("books");
  mkdirSync(folder, { recursive: true });
  for (const [from, name] of [
    ["xlsfile/testdata/sample.xls", "old.xls"],
    ["odsfile/testdata/locked-whole.ods", "locked.ods"],
  ]) {
    copyFileSync(`../internal/${from}`, `${folder}/${name}`);
  }
  writeFileSync(`${folder}/shop.accdb`, "x");
  await page.goto("/connect");
  await openFiles(page, [folder]);
  const asked = openDialog(page, "Password for locked.ods");
  await asked.getByLabel("Password", { exact: true }).fill("sekret");
  await page.keyboard.press("Enter");
  const left = openDialog(page, "1 file not opened");
  await expect(left).toContainText("it is an Access database, which opens by itself");
  await left.getByRole("button", { name: "Close", exact: true }).last().click();
  for (const name of ["old_Orders", "locked_Orders"]) {
    await openTable(page, "main", name);
    for (const value of ["2024-03-01", "1234.5", "01234", "36:05:07"]) {
      await expect(cell(page, value), `${value} of ${name}`).toBeVisible();
    }
  }
  await page.getByRole("button", { name: "New query" }).first().click();
  await runQuery(
    page,
    `SELECT count(*) || ' the same' AS line FROM "old_Orders" o JOIN "locked_Orders" l
       ON l.id = o.id AND l.name = o.name AND l.at = o.at AND l.half = o.half`,
  );
  await expect(cell(page, "1 the same")).toBeVisible();
});

test("a dBASE file leaves out its deleted rows, and says that its encoding is a guess", async ({
  page,
}, testInfo) => {
  const paths = dataFiles(testInfo.outputPath("files"), { "customers.dbf": customers });
  await page.goto("/connect");
  await openFiles(page, paths);
  await expect(range(page)).toHaveText("1–2 of 2");
  await expect(readAs(page)).toHaveText("dBASE III · 1 deleted row left out");
  await expect(cell(page, "overflow")).toBeVisible();
  await expect(cell(page, "Zo‰")).toBeVisible();

  await page.getByRole("button", { name: /^encoding not stated/ }).click();
  const dialog = openDialog(page, "Read customers.dbf as");
  await dialog.getByRole("combobox", { name: "Encoding" }).click();
  await dialog.getByRole("option", { name: "CP850, Western Europe" }).click();
  await expect(dialog.getByRole("cell", { name: "Zoë" })).toBeVisible();
  await expect(dialog.getByText("The first rows with a letter outside ASCII")).toBeVisible();
  await dialog.getByRole("radio", { name: "Show them, marked" }).click();
  await dialog.getByRole("button", { name: "Read again" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(range(page)).toHaveText("1–3 of 3");
  await expect(cell(page, "Zoë")).toBeVisible();
  await expect(page.getByRole("deletion").filter({ hasText: "Gone" })).toBeVisible();
  await expect(page.getByRole("columnheader", { name: /^deleted/ })).toBeVisible();
});

for (const colorScheme of ["light", "dark"] as const) {
  test.describe(`in the ${colorScheme} scheme`, () => {
    test.use({ colorScheme });
    test("the screens of workbooks and JSON files are accessible", async ({ page }, testInfo) => {
      test.slow();
      const shoot = (name: string) =>
        process.env.DBSELECT_SHOTS
          ? page.screenshot({ path: `${process.env.DBSELECT_SHOTS}/${name}-${colorScheme}.png` })
          : undefined;
      const paths = dataFiles(testInfo.outputPath("files"), {
        "orders.xlsx": orders,
        "people.json": people,
        "customers.dbf": customers,
      });
      await page.goto("/connect");
      await openFiles(page, paths);
      await expect(range(page)).toHaveText("1–3 of 3");
      await expectAccessible(page, "a sheet's rows");
      await shoot("sheet");
      await readAs(page).click();
      const dialog = openDialog(page, "Read Q2 of orders.xlsx as");
      await expect(dialog.getByRole("button", { name: "Make row 3 the header" })).toBeVisible();
      await expectAccessible(page, "how a sheet is read");
      await shoot("sheet-read-as");
      await dialog.getByRole("button", { name: "Cancel" }).click();
      await expect(dialog).toHaveCount(0);
      await page.getByRole("tab", { name: /^Problems/ }).click();
      await expect(page.getByRole("heading", { name: "Excel errors" })).toBeVisible();
      await expectAccessible(page, "a sheet's problems");
      await shoot("sheet-problems");
      await openTable(page, "main", "people");
      await readAs(page).click();
      const json = openDialog(page, "Read people.json as");
      await expect(json.getByRole("columnheader", { name: "address" })).toBeVisible();
      await expectAccessible(page, "how a JSON file is read");
      await shoot("json-read-as");
      await json.getByRole("button", { name: "Cancel" }).click();
      await expect(json).toHaveCount(0);
      await openTable(page, "main", "customers");
      await expect(cell(page, "overflow")).toBeVisible();
      await expectAccessible(page, "a dBASE file's rows");
      await shoot("dbf");
      await readAs(page).click();
      const dbase = openDialog(page, "Read customers.dbf as");
      await expect(dbase.getByRole("columnheader", { name: "AMOUNT" })).toBeVisible();
      await expectAccessible(page, "how a dBASE file is read");
      await shoot("dbf-read-as");
      await dbase.getByRole("button", { name: "Cancel" }).click();
      await expect(dbase).toHaveCount(0);
      await page.setViewportSize({ width: 390, height: 844 });
      await expectAccessible(page, "a dBASE file in a phone's width");
      await shoot("dbf-390");
      await page.goto(page.url().replace(/customers$/, "orders_Q2"));
      await expect(range(page)).toHaveText("1–3 of 3");
      await expectAccessible(page, "a sheet in a phone's width");
      await shoot("sheet-390");
      await readAs(page).click();
      await expect(dialog.getByRole("button", { name: "Make row 3 the header" })).toBeVisible();
      await expectAccessible(page, "how a sheet is read, in a phone's width");
      await shoot("sheet-read-as-390");
    });
  });
}
