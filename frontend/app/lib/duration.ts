import { create } from "@bufbuild/protobuf";
import { DurationSchema, type Duration } from "@bufbuild/protobuf/wkt";

export function durationMs(d: Duration): number {
  return Number(d.seconds) * 1000 + d.nanos / 1e6;
}

// "ms" comes before "m" so the longer unit is the one matched.
const UNIT_MS: Record<string, number> = { h: 3_600_000, ms: 1, m: 60_000, s: 1000 };
const PARTS = /(\d+(?:\.\d+)?)(h|ms|m|s)/g;
const WHOLE = /^(?:\d+(?:\.\d+)?(?:h|ms|m|s))+$/;

/** durationText writes a duration as the config file does: "30s", "5m", "1h30m". */
export function durationText(d: Duration | undefined): string {
  let ms = d ? Math.round(durationMs(d)) : 0;
  if (ms <= 0) {
    return "0s";
  }
  let text = "";
  for (const unit of ["h", "m", "s", "ms"]) {
    const size = UNIT_MS[unit]!;
    const count = Math.floor(ms / size);
    if (count > 0) {
      text += `${count}${unit}`;
      ms -= count * size;
    }
  }
  return text;
}

/** parseDurationText reads that notation. A bare number has no unit and is refused, as is a negative. */
export function parseDurationText(text: string): Duration | undefined {
  const trimmed = text.trim();
  if (!WHOLE.test(trimmed)) {
    return undefined;
  }
  let ms = 0;
  for (const [, amount, unit] of trimmed.matchAll(PARTS)) {
    ms += Number(amount) * UNIT_MS[unit!]!;
  }
  ms = Math.round(ms);
  return create(DurationSchema, {
    seconds: BigInt(Math.floor(ms / 1000)),
    nanos: (ms % 1000) * 1_000_000,
  });
}
