import { expect, test, type Page } from "@playwright/test";

import {
  connect,
  connectionMenu,
  copiedImage,
  downloaded,
  exportChart,
  openTable,
  pixels,
  pngOf,
  searchPalette,
  surface,
  toast,
} from "./helpers";

/**
 * centred opens the e2e schema's diagram from the Table actions of dependents: that table and editable, which its
 * key references, and no other.
 */
async function centred(page: Page) {
  await connect(page);
  await openTable(page, "e2e", "dependents");
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name: "ER diagram" }).click();
  await page.waitForURL(/\/er\/e2e\?focus=dependents$/);
  const diagram = page.getByRole("group", { name: "ER diagram of e2e" });
  await expect(diagram.getByRole("link", { name: "Open dependents" })).toBeVisible();
  return diagram;
}

/** closed waits for the Export menu to close after a pick: opened again while it closes, a submenu stays shut. */
async function closed(page: Page) {
  await expect(page.getByRole("menuitem", { name: "Copy as Mermaid" })).toBeHidden();
}

/** copiedAs picks a text of the diagram's Export, and reads the clipboard once the toast says it was copied. */
async function copiedAs(page: Page, format: "Mermaid" | "PlantUML") {
  await page.getByRole("button", { name: "Export", exact: true }).click();
  await page.getByRole("menuitem", { name: `Copy as ${format}` }).click();
  await expect(toast(page, `Copied the diagram as ${format}`)).toBeVisible();
  await closed(page);
  return page.evaluate(() => navigator.clipboard.readText());
}

/** saved picks a download of the diagram's Export on a backdrop, and returns the file. */
async function saved(page: Page, menu: "Download PNG" | "Download SVG", backdrop: string) {
  const download = page.waitForEvent("download");
  await exportChart(page, menu, backdrop);
  const file = await downloaded(download);
  await closed(page);
  return file;
}

/** fromPalette runs a command of the palette by its name. */
async function fromPalette(page: Page, command: string) {
  await searchPalette(page, command);
  await expect(page.getByRole("option", { name: command })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await page.keyboard.press("Enter");
}

/**
 * pictureOf reads an exported SVG as a browser parses a file of it: whether it is one, its size, what is laid
 * under the drawing, each text with the ink it is written in, and where editable's name stands: the block that
 * heads its box, and the block's fill.
 */
function pictureOf(page: Page, file: Buffer) {
  return page.evaluate((text) => {
    const parsed = new DOMParser().parseFromString(text, "image/svg+xml");
    const root = parsed.documentElement;
    const texts = [...root.querySelectorAll("text")];
    const head = texts.find((t) => t.textContent === "editable")?.previousElementSibling;
    const [x = 0, y = 0] = (
      head
        ?.closest("g[transform]")
        ?.getAttribute("transform")
        ?.match(/-?[\d.]+/g) ?? []
    ).map(Number);
    return {
      valid: root.localName === "svg" && parsed.querySelector("parsererror") === null,
      viewBox: root.getAttribute("viewBox"),
      width: Number(root.getAttribute("width")),
      height: Number(root.getAttribute("height")),
      family: root.getAttribute("font-family"),
      under: root.querySelector(":scope > rect")?.getAttribute("fill") ?? null,
      texts: texts.map((t) => [t.textContent, t.getAttribute("fill")]),
      name: {
        x,
        y,
        width: Number(head?.getAttribute("width")),
        height: Number(head?.getAttribute("height")),
        fill: head?.getAttribute("fill") ?? null,
      },
    };
  }, file.toString("utf8"));
}

/** hex is a pixel as an SVG's attribute writes its color. */
const hex = (pixel: number[]) =>
  `#${pixel
    .slice(0, 3)
    .map((v) => v.toString(16).padStart(2, "0"))
    .join("")}`;

test("a table's ER diagram draws it and the tables its keys reach, and opens one on click", async ({
  page,
}) => {
  const diagram = await centred(page);
  await expect(page.getByRole("link", { name: "e2e diagram" })).toBeVisible();
  await expect(diagram.getByRole("link", { name: "Open editable" })).toBeVisible();
  await expect(diagram.getByRole("link", { name: "Open customers" })).toHaveCount(0);
  await expect(diagram.locator(".er-edge title")).toContainText(
    "dependents (editable_id) references editable (id)",
  );
  // A box lists its table's key columns and counts the rest.
  const editable = diagram.locator("[data-table='editable']");
  await expect(editable.locator("text")).toHaveText(["editable", "id", "integer", "+2 columns"]);
  // Centred on a table, the diagram can go back to the whole schema.
  await expect(page.getByRole("combobox", { name: "Centre on" })).toHaveValue("dependents");

  // The keys pan and zoom it, and its buttons zoom it and fit it to its pane again.
  const view = diagram.locator(".er-view");
  const drawn = () => view.evaluate((el) => (el as SVGGElement).style.transform);
  await page.getByRole("button", { name: "Fit" }).click();
  const fitted = await drawn();
  await diagram.focus();
  await page.keyboard.press("ArrowRight");
  await expect.poll(drawn).not.toBe(fitted);
  const panned = await drawn();
  await page.keyboard.press("+");
  await expect.poll(drawn).not.toBe(panned);
  const zoomed = await drawn();
  await page.getByRole("button", { name: "Zoom out" }).click();
  await expect.poll(drawn).not.toBe(zoomed);
  await page.getByRole("button", { name: "Fit" }).click();
  await expect.poll(drawn).toBe(fitted);

  await diagram.getByRole("link", { name: "Open editable" }).click();
  await page.waitForURL(/\/t\/e2e\/editable$/);
});

test("the connection menu's ER diagram draws a whole schema, another picked, and dims what the filter leaves out", async ({
  page,
}) => {
  await connect(page);
  await connectionMenu(page, "ER diagram");
  await page.waitForURL(/\/er\/public$/);
  await page.getByRole("combobox", { name: "Schema" }).click();
  await page.getByRole("option", { name: "e2e", exact: true }).click();
  await page.waitForURL(/\/er\/e2e$/);
  const diagram = page.getByRole("group", { name: "ER diagram of e2e" });
  await expect(diagram.getByRole("link", { name: "Open customers" })).toBeVisible();
  await expect(diagram.getByRole("link", { name: "Open dependents" })).toBeVisible();

  const filter = page.getByPlaceholder("Dim all but a table or column…");
  await filter.fill("editable_id");
  await expect(page.getByText(/^\d+ of \d+ match$/)).toBeVisible();
  await expect(
    diagram.locator(".er-dim").filter({ has: page.getByRole("link", { name: "Open customers" }) }),
  ).toHaveCount(1);
  await expect(
    diagram.locator(".er-dim").filter({ has: page.getByRole("link", { name: "Open dependents" }) }),
  ).toHaveCount(0);
  // A column a box only counts is not drawn, so the filter does not find it.
  await filter.fill("legacy");
  await expect(page.getByText(/^0 of \d+ match$/)).toBeVisible();

  // A phone's width gives the filter a row of its own under the bar, where Centre on, Export, and the count of
  // matches left it none, and nothing lies over Export.
  await page.setViewportSize({ width: 390, height: 844 });
  const bar = page.getByRole("toolbar", { name: "ER diagram" });
  await expect(bar.getByRole("searchbox")).toHaveCount(0);
  await expect(filter).toHaveValue("legacy");
  await page.getByRole("button", { name: "Export", exact: true }).click();
  await expect(page.getByRole("menuitem", { name: "Download SVG" })).toBeVisible();
});

test("a diagram copies as Mermaid and as PlantUML, the tables drawn with every column", async ({
  page,
  context,
}) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await centred(page);

  // label and qty are no key's columns: the drawing counts them, and the text names them.
  const mermaid = await copiedAs(page, "Mermaid");
  expect(mermaid).toContain("erDiagram");
  expect(mermaid).toMatch(/editable \{[^}]*\btext label\b[^}]*\binteger qty\b/);
  expect(mermaid).toMatch(/dependents \S+ editable : /);
  // Only the tables drawn are written.
  expect(mermaid).not.toContain("customers");

  const plantuml = await copiedAs(page, "PlantUML");
  expect(plantuml).toContain("@startuml");
  expect(plantuml).toMatch(
    /entity "editable" as \w+ \{[^}]*\blabel : text\b[^}]*\bqty : integer\b/,
  );
  expect(plantuml).not.toContain("customers");

  // The clipboard holds the PlantUML until the palette's command has written over it.
  await fromPalette(page, "Copy as Mermaid");
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(mermaid);
});

test("a diagram downloads as an SVG that stands alone and a PNG twice its size, on a light, dark, or transparent backdrop, and copies as an image", async ({
  page,
  context,
}) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await centred(page);

  // Each backdrop is drawn in its own scheme, whichever the page shows, and a transparent one in the page's.
  const surfaces = { Light: await surface(page, "light"), Dark: await surface(page, "dark") };
  expect(surfaces.Light).not.toEqual(surfaces.Dark);
  const pictures: Record<string, Awaited<ReturnType<typeof pictureOf>>> = {};
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const backdrop of ["Light", "Dark", "Transparent"] as const) {
      const from = `${backdrop} from ${scheme}`;
      const svg = await saved(page, "Download SVG", backdrop);
      expect(svg.name).toBe("e2e-er-diagram.svg");
      // Nothing is left for the page's stylesheet to say, or for a viewer that is no browser to misread.
      expect(svg.bytes.toString("utf8"), from).not.toMatch(/class=|var\(|oklch|context-stroke/);
      const picture = await pictureOf(page, svg.bytes);
      expect(picture, from).toMatchObject({
        valid: true,
        viewBox: `0 0 ${picture.width} ${picture.height}`,
        under: backdrop === "Transparent" ? null : hex(surfaces[backdrop]),
      });
      // The font by its bundled name, then by the name an installed copy has, then what every viewer has.
      expect(picture.family, from).toMatch(
        /^'JetBrains Mono Variable', 'JetBrains Mono', .*\bmonospace$/,
      );
      expect(picture.texts.map(([text]) => text)).toEqual(
        expect.arrayContaining(["dependents", "editable", "editable_id", "+2 columns"]),
      );
      // A key's kind is written, not drawn as the tab's Pro icon, whose paths a file may not hand on.
      expect(picture.texts.map(([text]) => text)).toEqual(expect.arrayContaining(["PK", "FK"]));
      expect(svg.bytes.toString("utf8"), from).not.toContain(" scale(");
      pictures[from] = picture;

      const png = await saved(page, "Download PNG", backdrop);
      expect(png.name).toBe("e2e-er-diagram.png");
      expect(pngOf(png.bytes), from).toEqual({
        width: picture.width * 2,
        height: picture.height * 2,
      });
      const read = await pixels(page, png.bytes);
      expect(read.corner, from).toEqual(
        backdrop === "Transparent" ? [0, 0, 0, 0] : surfaces[backdrop],
      );
      expect(read.drawn, from).toBeGreaterThan(0.01);
      // The text is written too: inside the block that heads editable, clear of its frame, its name is the only
      // thing not the block's fill. A PNG whose font had not loaded would be the block alone.
      const { name } = picture;
      const block = await pixels(page, png.bytes, {
        x: Math.ceil((name.x + 4) * 2),
        y: Math.ceil((name.y + 4) * 2),
        width: Math.floor((name.width - 8) * 2),
        height: Math.floor((name.height - 8) * 2),
      });
      expect(hex(block.corner), from).toBe(name.fill);
      expect(block.drawn, from).toBeGreaterThan(0.03);
    }
  }
  expect(pictures["Light from dark"]).toEqual(pictures["Light from light"]);
  expect(pictures["Dark from light"]).toEqual(pictures["Dark from dark"]);
  expect(pictures["Light from light"]!.texts).not.toEqual(pictures["Dark from dark"]!.texts);
  expect(pictures["Transparent from light"]).toEqual({
    ...pictures["Light from light"],
    under: null,
  });
  expect(pictures["Transparent from dark"]).toEqual({ ...pictures["Dark from dark"], under: null });

  // The palette's downloads are on the page's scheme, which is dark here.
  const download = page.waitForEvent("download");
  await fromPalette(page, "Download SVG");
  expect(await pictureOf(page, (await downloaded(download)).bytes)).toEqual(
    pictures["Dark from dark"],
  );
  await page.emulateMedia({ colorScheme: null });

  const { width, height } = pictures["Dark from dark"]!;
  await exportChart(page, "Copy image", "Dark");
  await expect(toast(page, "Copied the diagram as an image")).toBeVisible();
  expect(await copiedImage(page)).toEqual({
    types: ["image/png"],
    width: width * 2,
    height: height * 2,
  });
});
