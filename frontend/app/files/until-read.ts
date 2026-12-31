import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { type ColumnFilter, ColumnFilterSchema } from "~/gen/dbselect/v1/result_pb";

/**
 * untilRead asks again for what of a file outlives a request's time: the server reads on, and answers from where it
 * is.
 */
export async function untilRead<T>(ask: () => Promise<T>, signal: AbortSignal): Promise<T> {
  for (;;) {
    try {
      return await ask();
    } catch (err) {
      const late = err instanceof ConnectError && err.code === Code.DeadlineExceeded;
      if (!late || signal.aborted) {
        throw err;
      }
    }
  }
}

/** searching is the filter that any column may meet, which a search of a file's rows is. */
export function searching(text: string): ColumnFilter[] {
  return text === ""
    ? []
    : [create(ColumnFilterSchema, { match: { case: "contains", value: text } })];
}
