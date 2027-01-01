// just shots: photographs the app for its docs and for dbselect.app's landing page. It starts the compose databases
// the shots open (shots/app.ts), loads the demo (shots/demo.ts), then takes every shot the modules under shots/
// define, each in a light and a dark window on an instance of its own, and writes it at twice its size and at its
// size as WebP, with every shot's size and pins in one JSON file.
//
//   node e2e/shots.ts [--only=<module>[,<module>]] [--shot=<name>[,<name>]] [--scheme=light|dark] [--out=<dir>]
//                     [--binary=<path>]
//
// With no flag but --binary it replaces docs/shots/ whole, shots.json with it. With any other, it adds what it takes
// to them, or to <dir> and <dir>/shots.json. The app is this tree's bin/dbselect-dev, from `just build`, or the dev
// build --binary or SHOTS_BINARY names. SHOTS_PORT and SHOTS_MCP_PORT (8086, 8087) are the instance's, so runs side
// by side take ports of their own.
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "@playwright/test";
import sharp from "sharp";
import { steadyNetwork } from "./steady-network.ts";
import { shots as across } from "./shots/across.ts";
import { shots as ai } from "./shots/ai.ts";
import { appBinary, startApp, startDatabases } from "./shots/app.ts";
import { shots as backups } from "./shots/backups.ts";
import { shots as charts } from "./shots/charts.ts";
import { shots as connect } from "./shots/connect.ts";
import { loadDemo } from "./shots/demo.ts";
import { shots as debug } from "./shots/debug.ts";
import { shots as documents } from "./shots/documents.ts";
import { shots as editor } from "./shots/editor.ts";
import { shots as engines } from "./shots/engines.ts";
import { shots as files } from "./shots/files.ts";
import { shots as fleet } from "./shots/fleet.ts";
import { shots as hero } from "./shots/hero.ts";
import { shots as indexes } from "./shots/indexes.ts";
import { shots as moves } from "./shots/moves.ts";
import { shots as schema } from "./shots/schema.ts";
import { shots as office } from "./shots/office.ts";
import { shots as scripts } from "./shots/scripts.ts";
import { shots as settings } from "./shots/settings.ts";
import { shots as shell } from "./shots/shell.ts";
import { capture, type Pins, SCALE, type Scheme, type Shot } from "./shots/stage.ts";
import { shots as tables } from "./shots/tables.ts";
import { shots as tools } from "./shots/tools.ts";
import { shots as writes } from "./shots/writes.ts";

const MODULES = {
  hero,
  shell,
  tables,
  schema,
  editor,
  charts,
  ai,
  settings,
  tools,
  connect,
  engines,
  moves,
  files,
  writes,
  documents,
  fleet,
  office,
  backups,
  scripts,
  across,
  indexes,
  debug,
};
const SCHEMES: Scheme[] = ["light", "dark"];
const FLAGS = ["only", "shot", "scheme", "out", "binary"] as const;
const USAGE =
  "the flags are --only=<module>[,<module>], --shot=<name>[,<name>], --scheme=light|dark, --out=<dir>, and --binary=<path>";
// The demo's three databases, which every run loads.
const DEMO = ["mongodb", "redis"];
const KEBAB = /^[a-z0-9]+(-[a-z0-9]+)*$/;

type Entry = { width: number; height: number; pins?: Pins };

const root = fileURLToPath(new URL("..", import.meta.url));

function flags(args: string[]) {
  const given: Partial<Record<(typeof FLAGS)[number], string>> = {};
  for (const arg of args) {
    const [, name, value] = arg.match(/^--([a-z]+)=(.+)$/) ?? [];
    const known = FLAGS.find((flag) => flag === name);
    if (!known || !value) throw new Error(`${arg}: ${USAGE}`);
    given[known] = value;
  }
  return given;
}

function chosen(given: ReturnType<typeof flags>) {
  const every = Object.entries(MODULES).flatMap(([module, shots]) =>
    shots.map((shot) => ({ module, shot })),
  );
  const names = every.map(({ shot }) => shot.name);
  for (const { shot } of every) {
    if (!KEBAB.test(shot.name)) throw new Error(`${shot.name}: a shot's name is kebab-case`);
    if (names.indexOf(shot.name) !== names.lastIndexOf(shot.name))
      throw new Error(`${shot.name}: two shots have this name`);
    for (const pin of Object.keys(shot.pins ?? {})) {
      if (!KEBAB.test(pin)) throw new Error(`${shot.name}: its pin ${pin} is not kebab-case`);
    }
  }
  const only = given.only?.split(",");
  const named = given.shot?.split(",");
  for (const module of only ?? []) {
    if (!(module in MODULES))
      throw new Error(`--only=${module}: the modules are ${Object.keys(MODULES)}`);
  }
  for (const name of named ?? []) {
    if (!names.includes(name)) throw new Error(`--shot=${name}: the shots are ${names}`);
  }
  if (given.scheme && !SCHEMES.includes(given.scheme as Scheme))
    throw new Error(`--scheme=${given.scheme}: ${USAGE}`);
  return {
    shots: every
      .filter(
        ({ module, shot }) =>
          (only?.includes(module) ?? true) && (named?.includes(shot.name) ?? true),
      )
      .map(({ shot }) => shot),
    schemes: SCHEMES.filter((scheme) => !given.scheme || scheme === given.scheme),
  };
}

const ports = {
  ui: Number(process.env.SHOTS_PORT ?? 8086),
  mcp: Number(process.env.SHOTS_MCP_PORT ?? 8087),
};
const given = flags(process.argv.slice(2));
const whole = Object.keys(given).every((name) => name === "binary");
const { shots, schemes } = chosen(given);
const dir = given.out ? resolve(given.out) : join(root, "docs/shots");
const entriesFile = join(dir, "shots.json");

const binary = appBinary(root, given.binary ?? process.env.SHOTS_BINARY);
startDatabases(root, [...new Set([...DEMO, ...shots.flatMap((shot) => shot.engines ?? [])])]);
const release = await loadDemo(root, `on :${ports.ui}`);
mkdirSync(dir, { recursive: true });
const scratch = mkdtempSync(join(tmpdir(), "dbselect-shots-"));
const browser = await chromium.launch(steadyNetwork);
const before: Record<string, Entry> = existsSync(entriesFile)
  ? JSON.parse(readFileSync(entriesFile, "utf8"))
  : {};
const entries: Record<string, Entry> = {};
const written: string[] = [];
const failures: unknown[] = [];

// One scheme of a shot, on an instance of its own: the picture, its size in CSS pixels, and its pins.
async function take(shot: Shot, scheme: Scheme) {
  const app = await startApp(
    binary,
    mkdtempSync(join(scratch, "instance-")),
    { ...ports, mcp: shot.mcpPort ?? ports.mcp },
    { config: shot.config, installed: shot.installed, home: shot.home },
  );
  try {
    const failed = join(tmpdir(), `dbselect-shots-failed-${shot.name}-${scheme}.png`);
    const { png, pins } = await capture(browser, app, shot, scheme, failed);
    const { width, height } = await sharp(png).metadata();
    const entry: Entry = { width: width / SCALE, height: height / SCALE, ...(pins && { pins }) };
    if (!Number.isInteger(entry.width) || !Number.isInteger(entry.height)) {
      throw new Error(`${shot.name}: its clip is not whole CSS pixels`);
    }
    return { scheme, png, entry };
  } finally {
    await app.stop();
    await shot.after?.();
  }
}

const sizeOf = ({ width, height }: Entry) => `${width}x${height}`;

try {
  for (const shot of shots) {
    try {
      // Every scheme is taken before any is written: a page draws both at one size with one set of pins, so a shot
      // whose schemes disagree writes neither, and one scheme taken alone must agree with the size its other file
      // was written at.
      const taken = [];
      for (const scheme of schemes) taken.push(await take(shot, scheme));
      const kept = schemes.length < SCHEMES.length ? before[shot.name] : undefined;
      const expected = kept ?? taken[0]!.entry;
      for (const { scheme, entry } of taken) {
        if (sizeOf(entry) !== sizeOf(expected)) {
          throw new Error(
            `${shot.name}: ${sizeOf(entry)} in ${scheme}, ${sizeOf(expected)} in the other scheme`,
          );
        }
        if (JSON.stringify(entry.pins) !== JSON.stringify(taken[0]!.entry.pins)) {
          throw new Error(`${shot.name}: its pins differ from scheme to scheme`);
        }
      }
      for (const { scheme, png, entry } of taken) {
        const twice = `${shot.name}-${scheme}.webp`;
        const once = `${shot.name}-${scheme}-1x.webp`;
        const big = await sharp(png)
          .webp({ quality: 82, effort: 6, smartSubsample: true })
          .toFile(join(dir, twice));
        await sharp(png)
          .resize(entry.width, entry.height, { kernel: "lanczos3" })
          .webp({ quality: 86, effort: 6, smartSubsample: true })
          .toFile(join(dir, once));
        written.push(twice, once);
        console.log(`${twice}: ${sizeOf(entry)}, ${Math.round(big.size / 1000)} kB`);
      }
      entries[shot.name] = taken[0]!.entry;
    } catch (failure) {
      failures.push(failure);
      console.error(failure);
    }
  }
} finally {
  await browser.close();
  await release();
  rmSync(scratch, { recursive: true });
}

const complete = whole && failures.length === 0;
const kept = complete ? {} : before;
const sorted = Object.entries({ ...kept, ...entries }).sort(([a], [b]) => (a < b ? -1 : 1));
// A pin's two numbers on one line, as Prettier writes an array that fits.
const json = JSON.stringify(Object.fromEntries(sorted), null, 2).replace(
  /\[\s+(-?[\d.]+),\s+(-?[\d.]+)\s+\]/g,
  "[$1, $2]",
);
writeFileSync(entriesFile, json + "\n");
if (complete) {
  for (const file of readdirSync(dir)) {
    if (file !== "shots.json" && !written.includes(file)) rmSync(join(dir, file));
  }
}
if (failures.length > 0) {
  console.error(`${failures.length} of ${shots.length} shots failed`);
  process.exitCode = 1;
}
