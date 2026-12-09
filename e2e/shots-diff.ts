// just shots-diff: what a retake changed, to look at. For each shot in docs/shots/ whose file differs from the
// committed one, it saves the committed picture beside the new one, cropped to the rectangle that changed, in each
// scheme, and prints how much of the picture changed, so a retake's noise (a statement's milliseconds) is told from
// a screen the app changed. A picture whose size changed is saved whole.
//
//   node e2e/shots-diff.ts [--base=<commit>] [--out=<dir>]
//
// The sheets go to the repository's .dev/shots/diff/, replaced each run.
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import sharp from "sharp";

const args = process.argv.slice(2);
const flag = (name: string, fallback: string) =>
  args.find((arg) => arg.startsWith(`--${name}=`))?.slice(name.length + 3) ?? fallback;
const root = fileURLToPath(new URL("..", import.meta.url));
const base = flag("base", "HEAD");
const out = flag("out", join(root, ".dev/shots/diff"));
const SHOTS = "docs/shots";
// A channel that moves by less than this is the encoder's, not the app's.
const TOLERANCE = 24;
const MARGIN = 24;
const GAP = 12;

const git = (...given: string[]) =>
  execFileSync("git", ["-C", root, ...given], { encoding: "utf8", maxBuffer: 1 << 26 });

const changed = [
  ...git("diff", "--name-only", base, "--", SHOTS).split("\n"),
  ...git("ls-files", "--others", "--exclude-standard", "--", SHOTS).split("\n"),
]
  .flatMap((file) => {
    const [, name, scheme] = file.match(/\/([a-z0-9-]+)-(light|dark)\.webp$/) ?? [];
    return name && scheme ? [{ name, scheme }] : [];
  })
  .sort((a, b) => (a.name + a.scheme < b.name + b.scheme ? -1 : 1));

async function rgba(picture: Buffer | string) {
  const { data, info } = await sharp(picture)
    .ensureAlpha()
    .raw()
    .toBuffer({ resolveWithObject: true });
  return { data, width: info.width, height: info.height };
}

function committed(file: string): Buffer | undefined {
  try {
    return execFileSync("git", ["-C", root, "show", `${base}:${file}`], {
      maxBuffer: 1 << 26,
      stdio: ["ignore", "pipe", "ignore"],
    });
  } catch {
    return undefined;
  }
}

async function sheet(left: Buffer, right: Buffer, file: string) {
  const [a, b] = await Promise.all([sharp(left).metadata(), sharp(right).metadata()]);
  const width = a.width + GAP + b.width;
  const height = Math.max(a.height, b.height);
  await sharp({ create: { width, height, channels: 4, background: "#ff2d95" } })
    .composite([
      { input: left, left: 0, top: 0 },
      { input: right, left: a.width + GAP, top: 0 },
    ])
    .png()
    .toFile(file);
}

rmSync(out, { recursive: true, force: true });
mkdirSync(out, { recursive: true });
if (changed.length === 0) console.log(`no shot differs from ${base}`);
for (const { name, scheme } of changed) {
  const file = `${SHOTS}/${name}-${scheme}.webp`;
  const now = join(root, file);
  const before = committed(file);
  const target = join(out, `${name}-${scheme}.png`);
  if (!before) {
    await sharp(now).png().toFile(target);
    console.log(`${name} ${scheme}: new, ${target}`);
    continue;
  }
  const [was, is] = await Promise.all([rgba(before), rgba(readFileSync(now))]);
  if (was.width !== is.width || was.height !== is.height) {
    await sheet(await sharp(before).png().toBuffer(), await sharp(now).png().toBuffer(), target);
    console.log(
      `${name} ${scheme}: ${was.width}x${was.height} to ${is.width}x${is.height} (2x pixels), ${target}`,
    );
    continue;
  }
  const moved = (i: number) => Math.abs(was.data[i]! - is.data[i]!) > TOLERANCE;
  let count = 0;
  let [left, top, right, bottom] = [is.width, is.height, -1, -1];
  for (let y = 0; y < is.height; y++) {
    for (let x = 0; x < is.width; x++) {
      const i = (y * is.width + x) * 4;
      if (moved(i) || moved(i + 1) || moved(i + 2)) {
        count++;
        left = Math.min(left, x);
        right = Math.max(right, x);
        top = Math.min(top, y);
        bottom = Math.max(bottom, y);
      }
    }
  }
  if (count === 0) {
    console.log(`${name} ${scheme}: re-encoded only, no pixel moved past the tolerance`);
    continue;
  }
  const box = {
    left: Math.max(0, left - MARGIN),
    top: Math.max(0, top - MARGIN),
    width: Math.min(is.width, right + MARGIN + 1) - Math.max(0, left - MARGIN),
    height: Math.min(is.height, bottom + MARGIN + 1) - Math.max(0, top - MARGIN),
  };
  const crop = (picture: Buffer | string) => sharp(picture).extract(box).png().toBuffer();
  await sheet(await crop(before), await crop(now), target);
  const share = ((100 * count) / (is.width * is.height)).toFixed(2);
  console.log(
    `${name} ${scheme}: ${share}% of pixels in ${box.width}x${box.height} at ${box.left},${box.top} (2x pixels), ${target}`,
  );
}
