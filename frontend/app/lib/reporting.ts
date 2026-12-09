import { type DescMessage, type MessageShape, toJsonString } from "@bufbuild/protobuf";
import { type Timestamp, timestampDate } from "@bufbuild/protobuf/wkt";
import { queryOptions } from "@tanstack/react-query";

import {
  type CrashReport,
  CreateCrashReportRequestSchema,
  CreateSupportMessageRequestSchema,
  CreateUsageReportRequestSchema,
  type Feature,
  SupportType,
} from "~/gen/dbselect/report/v1/report_service_pb";
import {
  type GetReportingResponse,
  type LocalCrash,
  type OutboxItem,
  OutboxState,
  type Reporting,
} from "~/gen/dbselect/v1/reporting_service_pb";
import { queryClient, reportingClient } from "./api";
import { day } from "./license";
import { refreshUpdate } from "./update";

export const PRIVACY_URL = "https://dbselect.app/privacy";
export const SUPPORT_URL = "https://dbselect.app/support";

export const CRASH_HINT =
  "When dbSelect crashes, send the stack and its last log lines, so we can fix it.";
export const USAGE_HINT =
  "Once a day, send counts of what you used, with a random install ID, so we know what to improve.";
export const UPDATE_HINT =
  "Once a day, download the list of versions from dbselect.app. Nothing about you or your databases is sent.";

/** ReportingChoice is the three switches as they stand: what ChooseReporting saves. */
export type ReportingChoice = Pick<Reporting, "crashReports" | "usageAnalytics" | "updateCheck">;

export const reportingQuery = queryOptions({
  queryKey: ["reporting"],
  queryFn: () => reportingClient.getReporting({}),
});

export function refreshReporting() {
  return queryClient.invalidateQueries({ queryKey: reportingQuery.queryKey });
}

/** chooseReporting saves the three switches, then asks again what an update check that was turned on or off offers. */
export async function chooseReporting({
  crashReports,
  usageAnalytics,
  updateCheck,
}: ReportingChoice) {
  await reportingClient.chooseReporting({ crashReports, usageAnalytics, updateCheck });
  await Promise.all([refreshReporting(), refreshUpdate()]);
}

/** countUsage counts what only the window sees, never waiting on it nor minding a failure. */
export function countUsage(feature: Feature) {
  reportingClient.countUsage({ feature }).catch(() => undefined);
}

/** unanswered is whether the reporting screen still waits for its Continue: nothing is counted, sent, or fetched until then. */
export function unanswered(reporting: Reporting | undefined): boolean {
  return reporting !== undefined && reporting.chosenTime === undefined;
}

/** when is a moment as this machine's clock reads it. */
export function when(time: Timestamp | undefined): string {
  if (!time) return "";
  return timestampDate(time).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
}

function clip(text: string, most: number): string {
  const chars = Array.from(text);
  return chars.length <= most ? text : `${chars.slice(0, most - 1).join("")}…`;
}

/** crashWords is what a crash says of itself: the runtime's message, else how the binary ended. */
export function crashWords(report: CrashReport | undefined): string {
  if (report?.message) return report.message;
  if (report?.signal) return `stopped by ${report.signal}`;
  if (report?.exitCode) return `exited with code ${report.exitCode}`;
  return "";
}

/** crashTitle is the title the form takes when it is opened from a crash. */
export function crashTitle(report: CrashReport | undefined): string {
  const words = crashWords(report);
  return words ? `dbSelect crashed: ${clip(words, 80)}` : "dbSelect crashed";
}

export type CrashState = "sent" | "queued" | "refused" | "kept";

/** crashState is where a crash's report is: sent, waiting, refused by the site, or on this machine alone. */
export function crashState(crash: LocalCrash, items: OutboxItem[]): CrashState {
  const item = items.find(
    (i) => i.request.case === "crash" && i.request.value.crashReportId === crash.id,
  );
  switch (item?.state) {
    case OutboxState.SENT:
      return "sent";
    case OutboxState.REFUSED:
      return "refused";
    case OutboxState.QUEUED:
      return "queued";
  }
  return crash.queued ? "sent" : "kept";
}

const STATE_WORDS: Record<CrashState, string> = {
  sent: "Its report was sent.",
  queued: "Its report was queued.",
  refused: "Its report was refused by dbselect.app.",
  kept: "Its report was kept on this machine.",
};

export function crashStateWords(crash: LocalCrash, items: OutboxItem[]): string {
  return STATE_WORDS[crashState(crash, items)];
}

/** crashSentence is the crash callout's words. */
export function crashSentence(crash: LocalCrash, items: OutboxItem[]): string {
  return `dbSelect stopped unexpectedly at ${when(crash.report?.crashTime)}. ${crashStateWords(crash, items)}`;
}

/** shownCrash is the crash the callout shows: the newest not dismissed. */
export function shownCrash(response: GetReportingResponse | undefined): LocalCrash | undefined {
  return response?.crashes.find((c) => !c.dismissed);
}

export function waiting(items: OutboxItem[]): OutboxItem[] {
  return items.filter((i) => i.state === OutboxState.QUEUED);
}

export function gone(items: OutboxItem[]): OutboxItem[] {
  return items.filter((i) => i.state === OutboxState.SENT || i.state === OutboxState.REFUSED);
}

/** itemTitle names an item of the outbox by what it is. */
export function itemTitle(item: OutboxItem): string {
  switch (item.request.case) {
    case "crash":
      return `Crash report of ${when(item.request.value.crashReport?.crashTime)}`;
    case "usage": {
      const start = item.request.value.usageReport?.dayStartTime;
      return `Usage counts of ${day(start && timestampDate(start))}`;
    }
    case "support": {
      const message = item.request.value.supportMessage;
      const kind = message?.type === SupportType.FEATURE ? "Feature request" : "Bug report";
      return `${kind}: ${message?.title ?? ""}`;
    }
  }
  return "Report";
}

/** messageJson is a message as protojson writes it, indented. */
export function messageJson<Desc extends DescMessage>(
  schema: Desc,
  message: MessageShape<Desc> | undefined,
) {
  return message ? toJsonString(schema, message, { prettySpaces: 2 }) : "{}";
}

/** itemJson is exactly what an item sends, as JSON; a support message's license key is added when it goes. */
export function itemJson(item: OutboxItem): string {
  switch (item.request.case) {
    case "crash":
      return messageJson(CreateCrashReportRequestSchema, item.request.value);
    case "usage":
      return messageJson(CreateUsageReportRequestSchema, item.request.value);
    case "support":
      return messageJson(CreateSupportMessageRequestSchema, item.request.value);
  }
  return "{}";
}

const SETTLE_MS = 4000;
const SETTLE_EVERY_MS = 250;

/**
 * settled is the item as it stands once its first try is over: sent, refused, or still waiting, when a try failed
 * or a few seconds pass without either. Nothing waits on the network: the item is already queued.
 */
export async function settled(id: string): Promise<OutboxItem | undefined> {
  const end = Date.now() + SETTLE_MS;
  let seen: OutboxItem | undefined;
  for (;;) {
    const response = await queryClient.fetchQuery({ ...reportingQuery, staleTime: 0 });
    seen = response.items.find((i) => i.id === id) ?? seen;
    if (seen && seen.state !== OutboxState.QUEUED) return seen;
    if (response.sendError !== "" || Date.now() >= end) return seen;
    await new Promise((done) => setTimeout(done, SETTLE_EVERY_MS));
  }
}

export type Notice = { message: string; variant: "success" | "warning" | "danger" };

/** sentNotice is the toast after Send, from the item as its first try left it. */
export function sentNotice(item: OutboxItem | undefined): Notice {
  switch (item?.state) {
    case OutboxState.SENT:
      return { message: "Sent", variant: "success" };
    case OutboxState.REFUSED:
      return { message: `dbselect.app refused it: ${item.refusal}`, variant: "danger" };
  }
  return { message: "Queued: it goes when dbselect.app can be reached.", variant: "warning" };
}
