import type { Answer, Received, Release, StandInSite } from "../stand-in";
import { standInPort } from "../playwright.config";

/** standIn is the stand-in site of one server: what reached it, and how it answers next. */
export function standIn(site: StandInSite) {
  const url = `http://localhost:${standInPort}/stand-in/${site}`;
  const call = async (init?: RequestInit): Promise<Received[]> =>
    ((await (await fetch(url, init)).json()) as { received: Received[] }).received;
  return {
    received: () => call(),
    taken: async () => (await call()).filter((r) => r.answer === "ok"),
    answer: (answer: Answer, refusal = "") =>
      call({ method: "POST", body: JSON.stringify({ answer, refusal }) }),
    releases: (releases: Release[]) => call({ method: "POST", body: JSON.stringify({ releases }) }),
    reset: () => call({ method: "DELETE" }),
  };
}
