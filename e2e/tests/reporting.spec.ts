import { type ChildProcess, spawn } from "node:child_process";
import { once } from "node:events";
import { existsSync, mkdirSync, openSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { expect, type Page, test as base } from "@playwright/test";

import { NoteKind } from "../../frontend/app/gen/dbselect/release/v1/release_pb";
import { reportingPort, savedSQLiteName, siteOf, sqliteFile } from "../playwright.config";
import { connectSaved, flip, listening, openDialog, toast, writeSupport } from "./helpers";
import { endedKey } from "./keys";
import { standIn } from "./stand-in";

const site = standIn("reporting");
const binary = join(import.meta.dirname, "..", "..", "bin", "dbselect-dev");
const day = (offset: number) =>
  new Date(Date.now() + offset * 86_400_000).toISOString().slice(0, 10);
const answered = { crashReports: false, usageAnalytics: false, updateCheck: false, chosen: day(0) };

const PANIC = "panic: runtime error: index out of range [3] with length 3";

/** version is the build's, desktop/package.json's; after(n) the patch release n after it, which the stand-in lists. */
const version: string = JSON.parse(
  readFileSync(join(import.meta.dirname, "..", "..", "desktop", "package.json"), "utf8"),
).version;
const after = (n: number) => {
  const [major, minor, patch] = version.split(".").map(Number);
  return `${major}.${minor}.${patch! + n}`;
};

/** plantCrash leaves what a run that panicked leaves: its header, then the Go runtime's crash output. */
function plantCrash(reports: string) {
  const crashes = join(reports, "crashes");
  mkdirSync(crashes, { recursive: true, mode: 0o700 });
  const header = { version: "", start: new Date(Date.now() - 60_000).toISOString(), pid: 4242 };
  writeFileSync(
    join(crashes, "run.txt"),
    `${JSON.stringify(header)}\n${PANIC}\n\ngoroutine 1 [running]:\nmain.main()\n\t/build/cmd/dbselect/main.go:12 +0x1d\n`,
  );
}

/** plantYesterday leaves yesterday's counts, as a run that ended before midnight UTC keeps them. */
function plantYesterday(reports: string) {
  const usage = join(reports, "usage");
  mkdirSync(usage, { recursive: true, mode: 0o700 });
  writeFileSync(
    join(usage, `${day(-1)}.json`),
    JSON.stringify({
      dayStartTime: `${day(-1)}T00:00:00Z`,
      engines: ["sqlite"],
      features: [{ feature: "FEATURE_QUERIES_RUN", count: "3" }],
    }),
  );
}

type Start = { license?: object; reporting?: object; plant?: (reports: string) => void };

// Each test starts a dev build of its own, on a reports folder of its own, so what it plants is collected at start
// as a customer's next start collects it, and what it chooses is no other server's.
const test = base.extend<{ start: (options?: Start) => Promise<string> }>({
  start: async ({}, use, info) => {
    let child: ChildProcess | undefined;
    await use(async ({ license = { free: "noncommercial" }, reporting, plant } = {}) => {
      const dir = info.outputPath("app");
      const reports = join(dir, "reports");
      mkdirSync(reports, { recursive: true, mode: 0o700 });
      const config = join(dir, "config.json");
      writeFileSync(
        config,
        JSON.stringify({
          license,
          ...(reporting && { reporting }),
          connections: [{ name: savedSQLiteName, engine: "sqlite", file: sqliteFile }],
        }),
      );
      plant?.(reports);
      const ui = `localhost:${reportingPort}`;
      const keyring = join(dir, "keyring.json");
      child = spawn(binary, ["-ui", ui, "-keyring", keyring, "-site", siteOf("reporting")], {
        env: { ...process.env, DBSELECT_CONFIG: config },
        stdio: ["ignore", "ignore", openSync(join(dir, "log.txt"), "w")],
      });
      await expect.poll(() => listening(reportingPort)).toBe(true);
      return reports;
    });
    if (child && child.exitCode === null) {
      child.kill();
      await once(child, "exit");
    }
  },
});

test.use({ baseURL: `http://localhost:${reportingPort}` });
test.beforeEach(() => site.reset());

const methods = async () => (await site.received()).map((r) => r.method);

const SWITCHES = ["Crash reports", "Usage analytics", "Check for updates"];
const RECOMMENDATION = "We recommend turning all three on.";

function reportingScreen(page: Page) {
  return openDialog(page, "Crash reports, usage, and updates");
}

const continueOf = (page: Page) => reportingScreen(page).getByRole("button", { name: "Continue" });

/** turnOn turns one of the reporting screen's switches on, which all start off. */
async function turnOn(page: Page, name: string) {
  const turned = reportingScreen(page).getByRole("switch", { name });
  await expect(turned).not.toBeChecked();
  await flip(page, name);
  await expect(turned).toBeChecked();
}

test("unanswered, a crash waits and nothing else reaches the site", async ({ page, start }) => {
  await start({ plant: plantCrash });
  await page.goto("/connect");
  await expect(continueOf(page)).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(reportingScreen(page)).toHaveCount(0);
  const callout = page.locator("wa-callout").filter({ hasText: "stopped unexpectedly" });
  await expect(callout).toContainText(
    /dbSelect stopped unexpectedly at .+\. Its report was queued\./,
  );

  // A support message goes on its Send alone, after the crash queued before it, which may not go.
  await writeSupport(page, "Nothing else goes", "Only this message.");
  await expect(toast(page, "Sent")).toBeVisible();
  expect(await methods()).toEqual(["CreateSupportMessage"]);

  await callout.getByRole("button", { name: "Dismiss" }).click();
  await expect(callout).toBeHidden();
  await page.reload();
  await expect(continueOf(page)).toBeVisible();
  await expect(callout).toBeHidden();
});

test("every switch starts off under the recommendation, and Continue as they stand sends and downloads nothing", async ({
  page,
  start,
}) => {
  // Each switch has something to send or to fetch, were it on: a crash, yesterday's counts, a list of versions.
  await site.releases([
    { version: after(1), releaseTime: "2027-01-12T10:00:00Z" },
    { version, releaseTime: "2026-12-08T10:00:00Z" },
  ]);
  const reports = await start({
    plant: (reports) => {
      plantCrash(reports);
      plantYesterday(reports);
    },
  });
  await page.goto("/connect");
  const screen = reportingScreen(page);
  await expect(screen.getByText(RECOMMENDATION)).toBeVisible();
  for (const name of SWITCHES) {
    await expect(screen.getByRole("switch", { name })).not.toBeChecked();
  }
  await continueOf(page).click();
  await expect(screen).toHaveCount(0);

  // The answer is saved with every switch off: the crash stays on this machine, and no load asks again.
  await expect(page.getByText(/Its report was kept on this machine\./)).toBeVisible();
  const config = JSON.parse(readFileSync(join(reports, "..", "config.json"), "utf8")) as {
    reporting: Record<string, unknown>;
  };
  expect(config.reporting).toEqual({
    crashReports: false,
    usageAnalytics: false,
    updateCheck: false,
    chosen: expect.stringMatching(/^\d{4}-\d{2}-\d{2}$/),
  });

  await page.goto("/settings/reporting");
  for (const name of SWITCHES) {
    await expect(page.getByRole("switch", { name })).not.toBeChecked();
  }
  await expect(page.getByText("Nothing waits to be sent.")).toBeVisible();
  await expect(page.getByText("Nothing was sent in the last 30 days.")).toBeVisible();
  await expect(page.getByText("None while usage analytics are off.")).toBeVisible();
  await expect(reportingScreen(page)).toHaveCount(0);
  await expect(page.getByRole("button", { name: /^Update / })).toHaveCount(0);
  expect(existsSync(join(reports, "usage", "install-id"))).toBe(false);
  expect(existsSync(join(reports, "usage", `${day(-1)}.json`))).toBe(false);
  expect(await methods()).toEqual([]);
});

test("Continue with Crash reports alone on sends the crash, no counts, and fetches no list", async ({
  page,
  start,
}) => {
  await start({
    plant: (reports) => {
      plantCrash(reports);
      plantYesterday(reports);
    },
  });
  await page.goto("/connect");
  const screen = reportingScreen(page);
  await turnOn(page, "Crash reports");
  await screen.getByRole("button", { name: "Continue" }).click();
  await expect(screen).toHaveCount(0);

  // Continue sends what waits and may go at once.
  await expect.poll(methods).toEqual(["CreateCrashReport"]);
  const taken = await site.taken();
  const report = (taken[0]!.request as { crashReport: Record<string, string> }).crashReport;
  expect(report.kind).toBe("CRASH_KIND_FATAL");
  expect(report.message).toBe(PANIC);
  expect(report.stack).toContain("goroutine 1 [running]:\nmain.main()");

  await page.goto("/settings/reporting");
  const sent = page.getByRole("list", { name: "Sent", exact: true });
  await expect(sent.getByText(/^Crash report of /)).toBeVisible();
  await expect(page.getByText("None while usage analytics are off.")).toBeVisible();

  await page.goto("/connect");
  await expect(page.getByText(/Its report was sent\./)).toBeVisible();
});

test("yesterday's counts go once Continue turns usage analytics on", async ({ page, start }) => {
  const reports = await start({ plant: plantYesterday });
  await page.goto("/connect");
  await turnOn(page, "Usage analytics");
  await continueOf(page).click();
  await expect(reportingScreen(page)).toHaveCount(0);

  await expect.poll(methods).toEqual(["CreateUsageReport"]);
  const usage = ((await site.taken())[0]!.request as { usageReport: Record<string, unknown> })
    .usageReport;
  const id = readFileSync(join(reports, "usage", "install-id"), "utf8").trim();
  expect(id).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
  expect(usage.installId).toBe(id);
  expect(usage.dayStartTime).toBe(`${day(-1)}T00:00:00Z`);
  expect(usage.features).toEqual([{ feature: "FEATURE_QUERIES_RUN", count: "3" }]);

  await page.goto("/settings/reporting");
  await expect(page.getByText(id, { exact: true })).toBeVisible();
  await expect(
    page.getByRole("list", { name: "Sent", exact: true }).getByText(/^Usage counts of /),
  ).toBeVisible();
});

test("Send while the site is down queues at once, and Try again now sends what the page shows", async ({
  page,
  start,
}) => {
  await start({ reporting: answered });
  await site.answer("down");
  await page.goto("/connect");
  await expect(reportingScreen(page)).toHaveCount(0);
  await writeSupport(page, "Export drops a column", "A CSV export of e2e_customers has no email.");
  await expect(toast(page, "Queued: it goes when dbselect.app can be reached.")).toBeVisible();

  await site.answer("ok");
  await page.goto("/settings/reporting");
  const waiting = page.getByRole("list", { name: "Waiting to be sent" });
  await expect(waiting.getByText("Bug report: Export drops a column")).toBeVisible();
  await expect(page.getByText(/^The last try failed:/)).toBeVisible();
  await page.getByRole("button", { name: "Try again now" }).click();
  await expect(waiting).toBeHidden();

  const sent = page.getByRole("list", { name: "Sent", exact: true }).getByRole("listitem");
  await expect(sent).toContainText("Bug report: Export drops a column");
  await expect(sent).toContainText(/Sent /);
  await sent.getByText("Show the JSON").click();
  const shown = await sent
    .getByLabel("The JSON of Bug report: Export drops a column")
    .textContent();
  const taken = await site.taken();
  expect(taken.map((r) => r.method)).toEqual(["CreateSupportMessage"]);
  // The license key is added as it goes, and this copy holds none.
  const { licenseKey, ...request } = taken[0]!.request as Record<string, unknown>;
  expect(licenseKey ?? "").toBe("");
  expect(JSON.parse(shown ?? "")).toEqual(request);
});

test("a refusal shows the site's words", async ({ page, start }) => {
  await start({ reporting: answered });
  await site.answer("refuse", "Support messages are closed today");
  await page.goto("/connect");
  await writeSupport(page, "Refused", "The site will not take this.");
  await expect(
    toast(page, "dbselect.app refused it: Support messages are closed today"),
  ).toBeVisible();

  await page.goto("/settings/reporting");
  await expect(
    page
      .getByRole("list", { name: "Sent", exact: true })
      .getByText("Refused: Support messages are closed today"),
  ).toBeVisible();
  await expect(page.getByText("Nothing waits to be sent.")).toBeVisible();
});

test("usage analytics off removes the install ID, which Reset ID replaces", async ({
  page,
  start,
}) => {
  const reports = await start({ reporting: answered });
  const file = join(reports, "usage", "install-id");
  await page.goto("/settings/reporting");
  await expect(page.getByRole("heading", { name: "Privacy", exact: true })).toBeVisible();
  await expect(page.getByText("None while usage analytics are off.")).toBeVisible();

  await flip(page, "Usage analytics");
  await expect(page.getByRole("button", { name: "Reset ID" })).toBeVisible();
  const first = readFileSync(file, "utf8").trim();
  await expect(page.getByText(first, { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Reset ID" }).click();
  await expect(page.getByText(first, { exact: true })).toBeHidden();
  const second = readFileSync(file, "utf8").trim();
  expect(second).not.toBe(first);
  await expect(page.getByText(second, { exact: true })).toBeVisible();

  await flip(page, "Usage analytics");
  await expect(page.getByText("None while usage analytics are off.")).toBeVisible();
  expect(existsSync(file)).toBe(false);
});

test("the crash callout opens the form filled, and the message carries the crash whole", async ({
  page,
  start,
}) => {
  await start({ reporting: answered, plant: plantCrash });
  await page.goto("/connect");
  const callout = page.locator("wa-callout").filter({ hasText: "stopped unexpectedly" });
  await expect(callout).toContainText("Its report was kept on this machine.");
  await connectSaved(page, savedSQLiteName);
  await expect(callout).toBeVisible();

  await callout.getByRole("button", { name: "Tell us what happened" }).click();
  const form = openDialog(page, "Report a bug");
  await expect(form.getByRole("textbox", { name: /^Title/ })).toHaveValue(
    `dbSelect crashed: ${PANIC}`,
  );
  await expect(form.getByRole("switch", { name: /^The crash report of / })).toBeChecked();
  await form.getByText("Show the crash report").click();
  await expect(form.getByLabel("The crash report")).toContainText("goroutine 1 [running]:");
  await form.getByRole("textbox", { name: /^Text/ }).fill("It crashed on start.");
  await form.getByRole("button", { name: "Send" }).click();
  await expect(toast(page, "Sent")).toBeVisible();
  await expect(callout).toBeHidden();

  const taken = await site.taken();
  expect(taken.map((r) => r.method)).toEqual(["CreateSupportMessage"]);
  const message = (
    taken[0]!.request as {
      supportMessage: { crashReport: Record<string, string>; crashReportId: string };
    }
  ).supportMessage;
  expect(message.crashReport.kind).toBe("CRASH_KIND_FATAL");
  expect(message.crashReport.stack).toContain("goroutine 1 [running]:");
  expect(message.crashReportId).not.toBe("");
});

test("Check for updates off fetches nothing; on, the list once, naming nothing of the install", async ({
  page,
  start,
}) => {
  await site.releases([
    { version: after(1), releaseTime: "2027-01-12T10:00:00Z" },
    { version, releaseTime: "2026-12-08T10:00:00Z" },
  ]);
  await start();
  await page.goto("/connect");
  const screen = reportingScreen(page);
  await expect(screen.getByRole("switch", { name: "Check for updates" })).not.toBeChecked();
  await continueOf(page).click();
  await expect(screen).toHaveCount(0);

  await page.goto("/settings/reporting");
  await expect(page.getByRole("switch", { name: "Check for updates" })).not.toBeChecked();
  expect(await methods()).toEqual([]);
  await flip(page, "Check for updates");
  await expect.poll(methods).toEqual(["GetReleases"]);
  expect((await site.received())[0]!.request).toEqual({
    url: "/reporting/api/releases",
    userAgent: "dbSelect",
    cookie: "",
  });

  const badge = page.getByRole("button", { name: `Update ${after(1)}` });
  await expect(badge).toBeVisible();
  await badge.click();
  const dialog = openDialog(page, `dbSelect ${after(1)} is out`);
  await expect(dialog).toContainText(`Released Jan 12, 2027. You run ${version}`);
  await expect(dialog.getByRole("link", { name: "Download" })).toHaveAttribute(
    "href",
    "https://dbselect.app/download",
  );
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);

  // A switch saved again the same day fetches nothing more; the check off takes the badge. A switch pressed before
  // the page disables them for the first save is lost, so the second waits for that save.
  const saved = page.waitForResponse((response) => response.url().endsWith("/ChooseReporting"));
  await flip(page, "Crash reports");
  await saved;
  await flip(page, "Check for updates");
  await expect(badge).toBeHidden();
  expect(await methods()).toEqual(["GetReleases"]);
});

test("the update dialog shows what each newer release brings, and links every release's notes", async ({
  page,
  start,
}) => {
  await site.releases([
    {
      version: after(2),
      releaseTime: "2027-02-03T10:00:00Z",
      summary: "Faster results.",
      notes: [
        { kind: NoteKind.NEW, text: "Export all rows to a file." },
        { kind: NoteKind.FIXED, text: "A `FLOAT` column shows its type." },
      ],
    },
    {
      version: after(1),
      releaseTime: "2027-01-12T10:00:00Z",
      summary: "A security fix.",
      notes: [{ kind: NoteKind.SECURITY, text: "A fix." }],
    },
    { version, releaseTime: "2026-12-08T10:00:00Z", summary: "This build's own." },
  ]);
  await start();
  await page.goto("/connect");
  await turnOn(page, "Check for updates");
  await continueOf(page).click();
  await expect(reportingScreen(page)).toHaveCount(0);

  await page.getByRole("button", { name: `Update ${after(2)}` }).click();
  const notes = openDialog(page, `dbSelect ${after(2)} is out`).getByRole("region", {
    name: "What's new",
  });
  await expect(notes.getByRole("heading", { level: 3 })).toHaveText([
    `${after(2)} · Feb 3`,
    `${after(1)} · Jan 12`,
  ]);
  await expect(notes.getByRole("heading", { level: 4 })).toHaveText(["New", "Fixed", "Security"]);
  await expect(notes).toContainText("Faster results.");
  await expect(notes.locator("code")).toHaveText("FLOAT");
  await expect(notes).not.toContainText("This build's own.");
  await expect(notes.getByRole("link", { name: "All release notes" })).toHaveAttribute(
    "href",
    "https://dbselect.app/releases",
  );
});

test("a key whose updates ended is offered its last covered version, and told a renewal covers the next", async ({
  page,
  start,
}) => {
  // endedKey's updates ended on 2026-01-01.
  await site.releases([
    { version: after(2), releaseTime: "2026-02-01T10:00:00Z", summary: "Past the key." },
    { version: after(1), releaseTime: "2025-12-01T10:00:00Z", summary: "Covered." },
  ]);
  await start({ license: { key: endedKey } });
  await page.goto("/connect");
  await turnOn(page, "Check for updates");
  await continueOf(page).click();
  await expect(reportingScreen(page)).toHaveCount(0);

  await page.getByRole("button", { name: `Update ${after(1)}` }).click();
  const dialog = openDialog(page, `dbSelect ${after(1)} is out`);
  await expect(dialog).toContainText(
    `${after(2)}, released Feb 1, 2026, came after your key's updates ended on Jan 1, 2026: a renewed key covers it.`,
  );
  await expect(page.getByRole("button", { name: `Update ${after(2)}` })).toHaveCount(0);
  await expect(dialog).toContainText("Covered.");
  await expect(dialog).not.toContainText("Past the key.");
});
