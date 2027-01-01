import { expect, it, vi } from "vitest";

import { askedPassword, connect } from "./unlock";

const api = vi.hoisted(() => ({ connect: vi.fn(), setOpenFiles: vi.fn() }));
vi.mock("~/lib/api", () => ({
  client: api,
  queryErrorOf: (error: unknown) => error,
}));

it("asks for one file's password after another's with no moment between when none is asked", async () => {
  const connection = { id: "c", files: { files: [] } };
  api.connect.mockImplementation(({ filePasswords }: { filePasswords: object }) =>
    "a.accdb" in filePasswords
      ? Promise.resolve({ connection, unopenedFiles: [{ path: "b.xlsx", locked: true }] })
      : Promise.reject(Object.assign(new Error("locked"), { lockedFiles: ["a.accdb"] })),
  );
  api.setOpenFiles.mockResolvedValue({ connection, unopenedFiles: [] });
  const seen: (string | null)[] = [];
  const stop = askedPassword.subscribe(() => {
    const asked = askedPassword.snapshot();
    const now = asked?.path ?? null;
    if (now !== seen.at(-1)) {
      seen.push(now);
    }
    if (asked && !asked.busy) {
      queueMicrotask(() => askedPassword.give("open sesame"));
    }
  });
  await connect({});
  stop();
  expect(seen).toEqual(["a.accdb", "b.xlsx", null]);
});
