import { expect, type Locator, type Page, test } from "@playwright/test";

import { connect } from "./helpers";
import { openSchema } from "./screens";

type Watched = Window & { settled?: boolean; closedAgain?: boolean };

/**
 * watchFold reads a fold's part from back-to-back tasks while the fold opens, each forcing layout as an input
 * event's hit test does, and keeps on the page whether any read found it closed again before the fold settled.
 */
async function watchFold(fold: Locator, part: string, start: string, end: string) {
  await fold.evaluate(
    (el, { part, start, end }) => {
      const body = el.shadowRoot!.querySelector(part)!;
      const w = window as Watched;
      w.settled = false;
      w.closedAgain = false;
      let watching = false;
      let opened = false;
      const channel = new MessageChannel();
      channel.port1.onmessage = () => {
        if (!watching) return;
        if (body.getBoundingClientRect().height > 0) opened = true;
        else if (opened) w.closedAgain = true;
        channel.port2.postMessage(0);
      };
      el.addEventListener(
        start,
        () => {
          watching = true;
          channel.port2.postMessage(0);
        },
        { once: true },
      );
      el.addEventListener(
        end,
        () => {
          watching = false;
          w.settled = true;
        },
        { once: true },
      );
    },
    { part, start, end },
  );
}

async function closedAgain(page: Page) {
  await expect.poll(() => page.evaluate(() => (window as Watched).settled)).toBe(true);
  return page.evaluate(() => (window as Watched).closedAgain);
}

// A click pressed on an opening fold's content is released over the same content, not over what a closed fold
// would leave there, so the click is not lost.
test("a fold stays open from the moment it opens", async ({ page }) => {
  await page.goto("/connect/new");
  const more = page.locator("wa-details.form-more");
  await watchFold(more, ".body", "wa-show", "wa-after-show");
  await more.getByText("More options", { exact: true }).click();
  expect(await closedAgain(page)).toBe(false);
});

test("a branch of the catalog stays open from the moment it opens", async ({ page }) => {
  await connect(page);
  const schema = await openSchema(page, "e2e");
  const sequences = schema
    .locator("wa-tree-item", { has: page.getByText("Sequences", { exact: true }) })
    .first();
  await expect(sequences).toHaveAttribute("aria-expanded", "false");
  await watchFold(sequences, ".children", "wa-expand", "wa-after-expand");
  await sequences.getByText("Sequences", { exact: true }).click();
  expect(await closedAgain(page)).toBe(false);
});
