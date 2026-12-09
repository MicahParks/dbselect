import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import {
  CrashReportSchema,
  CreateCrashReportRequestSchema,
  CreateSupportMessageRequestSchema,
  CreateUsageReportRequestSchema,
  SupportType,
} from "~/gen/dbselect/report/v1/report_service_pb";
import {
  GetReportingResponseSchema,
  LocalCrashSchema,
  OutboxItemSchema,
  OutboxState,
  ReportingSchema,
} from "~/gen/dbselect/v1/reporting_service_pb";
import {
  crashState,
  crashTitle,
  itemJson,
  itemTitle,
  sentNotice,
  shownCrash,
  unanswered,
} from "./reporting";

const crash = (id: string, queued = false, dismissed = false) =>
  create(LocalCrashSchema, { id, queued, dismissed, report: create(CrashReportSchema, {}) });

const crashItem = (id: string, state: OutboxState) =>
  create(OutboxItemSchema, {
    id: `20261126T140307Z-crash-${id}.json`,
    state,
    request: {
      case: "crash",
      value: create(CreateCrashReportRequestSchema, { crashReportId: id }),
    },
  });

describe("crashTitle", () => {
  it.each([
    [
      { message: "runtime error: index out of range [3] with length 3" },
      "dbSelect crashed: runtime error: index out of range [3] with length 3",
    ],
    [{ message: "x".repeat(81) }, `dbSelect crashed: ${"x".repeat(79)}…`],
    [{ message: "x".repeat(80) }, `dbSelect crashed: ${"x".repeat(80)}`],
    [{ signal: "SIGKILL" }, "dbSelect crashed: stopped by SIGKILL"],
    [{ exitCode: 2 }, "dbSelect crashed: exited with code 2"],
    [{}, "dbSelect crashed"],
  ])("%o is %s", (report, title) => {
    expect(crashTitle(create(CrashReportSchema, report))).toBe(title);
  });
});

describe("crashState", () => {
  it.each([
    ["an item sent", [crashItem("a", OutboxState.SENT)], false, "sent"],
    ["an item refused", [crashItem("a", OutboxState.REFUSED)], true, "refused"],
    ["an item waiting", [crashItem("a", OutboxState.QUEUED)], true, "queued"],
    ["another crash's item", [crashItem("b", OutboxState.SENT)], false, "kept"],
    ["queued and no longer listed", [], true, "sent"],
    ["never queued", [], false, "kept"],
  ])("%s", (_, items, queued, state) => {
    expect(crashState(crash("a", queued), items)).toBe(state);
  });
});

describe("shownCrash", () => {
  it("is the newest not dismissed", () => {
    const response = create(GetReportingResponseSchema, {
      crashes: [crash("newest", false, true), crash("next"), crash("oldest")],
    });
    expect(shownCrash(response)?.id).toBe("next");
  });
  it("is none when every crash is dismissed", () => {
    const response = create(GetReportingResponseSchema, { crashes: [crash("a", false, true)] });
    expect(shownCrash(response)).toBeUndefined();
  });
});

describe("unanswered", () => {
  it("waits for a choice until one is saved", () => {
    expect(unanswered(create(ReportingSchema, {}))).toBe(true);
    const chosen = create(ReportingSchema, {
      chosenTime: timestampFromDate(new Date("2026-11-26T00:00:00Z")),
    });
    expect(unanswered(chosen)).toBe(false);
    expect(unanswered(undefined)).toBe(false);
  });
});

describe("itemTitle and itemJson", () => {
  const support = (type: SupportType) =>
    create(OutboxItemSchema, {
      request: {
        case: "support",
        value: create(CreateSupportMessageRequestSchema, {
          supportMessageId: "0193",
          supportMessage: { type, title: "Export drops a column", text: "It does." },
        }),
      },
    });
  it("names a bug report and a feature request by their titles", () => {
    expect(itemTitle(support(SupportType.BUG))).toBe("Bug report: Export drops a column");
    expect(itemTitle(support(SupportType.FEATURE))).toBe("Feature request: Export drops a column");
  });
  it("names a day's counts by its UTC day", () => {
    const usage = create(OutboxItemSchema, {
      request: {
        case: "usage",
        value: create(CreateUsageReportRequestSchema, {
          usageReport: { dayStartTime: timestampFromDate(new Date("2026-11-25T00:00:00Z")) },
        }),
      },
    });
    expect(itemTitle(usage)).toBe("Usage counts of Nov 25, 2026");
  });
  it("writes the request alone, as protojson", () => {
    expect(JSON.parse(itemJson(support(SupportType.BUG)))).toEqual({
      supportMessage: {
        type: "SUPPORT_TYPE_BUG",
        title: "Export drops a column",
        text: "It does.",
      },
      supportMessageId: "0193",
    });
  });
});

describe("sentNotice", () => {
  it.each([
    [OutboxState.SENT, "", "Sent"],
    [
      OutboxState.REFUSED,
      "Too many reports today",
      "dbselect.app refused it: Too many reports today",
    ],
    [OutboxState.QUEUED, "", "Queued: it goes when dbselect.app can be reached."],
  ])("%s", (state, refusal, message) => {
    expect(sentNotice(create(OutboxItemSchema, { state, refusal })).message).toBe(message);
  });
  it("says queued of an item it never saw", () => {
    expect(sentNotice(undefined).message).toBe("Queued: it goes when dbselect.app can be reached.");
  });
});
