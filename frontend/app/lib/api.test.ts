import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { stoppedTitle, unchangedTitle } from "./api";

describe("the title of a change that failed", () => {
  const cases: Record<string, { error: unknown; known: boolean }> = {
    "a refusal": { error: new ConnectError("no such column", Code.InvalidArgument), known: true },
    "a time limit": { error: new ConnectError("timed out", Code.DeadlineExceeded), known: true },
    "a connection lost before the commit": {
      error: new ConnectError("unexpected EOF", Code.Unavailable),
      known: true,
    },
    "a commit without an answer": {
      error: new ConnectError("the database did not answer the commit", Code.Unknown),
      known: false,
    },
    "a proxy that gave up": { error: new ConnectError("HTTP 504", Code.Unavailable), known: false },
    "a server that is gone": { error: ConnectError.from(new TypeError("fetch")), known: false },
    "an error of the page's": { error: new TypeError("fetch"), known: false },
  };
  for (const [name, { error, known }] of Object.entries(cases)) {
    it(name, () => {
      expect(unchangedTitle(error, " in staging")).toBe(
        known
          ? "Nothing was changed in staging"
          : "Whether anything was changed in staging is not known",
      );
      expect(stoppedTitle(error, "1 of 2 stay")).toBe(
        `1 of 2 stay. The next was ${known ? "refused" : "not answered"}`,
      );
    });
  }
});
