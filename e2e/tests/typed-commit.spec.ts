import { connect as dial, createServer, type AddressInfo, type Socket } from "node:net";

import { expect, test, type Page } from "@playwright/test";

import { databaseURL } from "../playwright.config";
import { connect, connectOnce, postgres, runQuery, withSchemas } from "./helpers";

/**
 * silenced connects through a proxy that keeps back the server's answer to a statement which holds the word loseit,
 * and answers what then closes that connection.
 */
async function silenced(page: Page, body: (lose: () => void) => Promise<void>) {
  const server = new URL(databaseURL);
  const silent = new Set<Socket>();
  const proxy = createServer((client) => {
    const upstream = dial(Number(server.port || 5432), server.hostname);
    client.on("data", (sent) => {
      if (sent.includes("loseit")) {
        silent.add(client);
      }
      upstream.write(sent);
    });
    upstream.on("data", (answer) => {
      if (!silent.has(client)) {
        client.write(answer);
      }
    });
    for (const [one, other] of [
      [client, upstream],
      [upstream, client],
    ] as const) {
      one.on("error", () => other.destroy());
      one.on("close", () => other.destroy());
    }
  });
  await new Promise<void>((done) => proxy.listen(0, "127.0.0.1", done));
  try {
    const through = new URL(databaseURL);
    through.hostname = "127.0.0.1";
    through.port = String((proxy.address() as AddressInfo).port);
    through.searchParams.set("sslmode", "disable");
    await page.goto("/connect/new");
    await page.getByRole("tab", { name: "URL" }).click();
    await page.getByLabel("Connection URL").fill(through.href);
    await connectOnce(page);
    await body(() => silent.forEach((client) => client.destroy()));
  } finally {
    proxy.close();
  }
}

for (const cancelled of [false, true]) {
  const how = cancelled ? "was cancelled and then lost" : "is lost";
  test(`a write whose answer ${how} may have been kept`, async ({ page }) => {
    await withSchemas("CREATE TABLE SRC.kept (id integer)", async (schema) => {
      await silenced(page, async (lose) => {
        await runQuery(page, `INSERT INTO ${schema}.kept VALUES (1) /* loseit */`);
        await expect
          .poll(async () => (await postgres(`SELECT id FROM ${schema}.kept`)).length)
          .toBe(1);
        const toolbar = page.locator(".query-toolbar");
        if (cancelled) {
          await toolbar.getByRole("button", { name: "Cancel" }).click();
          await expect(toolbar.getByText("cancelling…")).toBeVisible();
        }
        lose();
        const results = page.getByRole("region", { name: "Results" });
        await expect(results.getByText("The changes may have been kept")).toBeVisible();
        await expect(results.getByText(/the database did not answer the commit/)).toBeVisible();
        await expect(results.getByText(/failed|Cancelled/)).toHaveCount(0);
        await expect(toolbar.getByText("no answer after")).toBeVisible();
      });
    });
  });
}

test("a cancelled block says that what it committed is kept", async ({ page }) => {
  await withSchemas("CREATE TABLE SRC.kept (id integer)", async (schema) => {
    await connect(page);
    await runQuery(
      page,
      `DO $$ BEGIN INSERT INTO ${schema}.kept VALUES (1); COMMIT; PERFORM pg_sleep(60); END $$`,
    );
    await expect.poll(async () => (await postgres(`SELECT id FROM ${schema}.kept`)).length).toBe(1);
    await page.locator(".query-toolbar").getByRole("button", { name: "Cancel" }).click();
    await expect(page.getByRole("heading", { name: "Cancelled" })).toBeVisible();
    await expect(page.getByText(/what it had committed by then is kept/)).toBeVisible();
  });
});
