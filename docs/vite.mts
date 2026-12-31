import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import type { createProcessor } from "@mdx-js/mdx";
import type mdx from "@mdx-js/rollup";
import type remarkGfm from "remark-gfm";
import type { Plugin } from "vite";

import type { DocsGroup, DocsPage, Heading, Shot } from "./ui/pages.ts";
import type { Section } from "virtual:docs/search";

const DIR = path.dirname(fileURLToPath(import.meta.url));
const PAGES_FILE = path.join(DIR, "pages.json");
const SHOTS_DIR = path.join(DIR, "shots");
const SHOTS_FILE = path.join(SHOTS_DIR, "shots.json");
const SEARCH_MODULE = "virtual:docs/search";
/** TABLE is the component whose data only the pages that draw it load. */
const TABLE = "CapabilityTable";
/** RESOLVED marks a virtual module's id once resolved, as Rollup's convention has it, so no other plugin loads it. */
const RESOLVED = "\0";
const SCHEMES = ["light", "dark"] as const;

/** SHARED is every package the docs' own files import: each resolves from the frontend that builds them. */
const SHARED = [
  "react",
  "react-dom",
  "react-router",
  "minisearch",
  "@awesome.me/webawesome-pro",
  "@fortawesome/sharp-solid-svg-icons",
];

type MdNode = {
  type: string;
  depth?: number;
  value?: string;
  name?: string | null;
  attributes?: { name?: string; value?: unknown }[];
  children?: MdNode[];
  data?: { hProperties?: Record<string, unknown> };
};

/** Density is how many of a picture's pixels draw one CSS pixel: a shot is taken at 2, and scaled down to 1. */
type Density = 1 | 2;

/** Taken is a shot as shots.json holds it: its size in CSS pixels, and its pins by percent of the picture. */
type Taken = Pick<Shot, "width" | "height" | "pins">;

/** Named is a Shot as a page writes it: the shot's name and the pins it numbers. */
type Named = { name: string; pins: string[] };

type PageSource = DocsPage & { file: string };

export function pageFile(slug: string) {
  return `${slug || "index"}.mdx`;
}

function readPages(): PageSource[] {
  return (JSON.parse(readFileSync(PAGES_FILE, "utf8")) as DocsGroup[]).flatMap((group) =>
    group.pages.map((page) => ({ ...page, file: path.join(DIR, pageFile(page.slug)) })),
  );
}

/** BLOCKS are the nodes whose children are read with a space between them: a list's items, a table's cells. */
const BLOCKS = new Set([
  "list",
  "listItem",
  "table",
  "tableRow",
  "blockquote",
  "mdxJsxFlowElement",
]);

function text(node: MdNode): string {
  if (node.value !== undefined && node.type !== "mdxjsEsm") return node.value;
  return (node.children ?? []).map(text).join(BLOCKS.has(node.type) ? " " : "");
}

function slugify(value: string) {
  return value
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-|-$/g, "");
}

/** outline gives each h2 and h3 its id, and reads the page's headings and the text under each. */
function outline(tree: MdNode) {
  const headings: Heading[] = [];
  const bodies: string[][] = [[]];
  const taken = new Map<string, number>();
  for (const node of tree.children ?? []) {
    if (node.type === "heading" && (node.depth === 2 || node.depth === 3)) {
      const title = text(node);
      const base = slugify(title) || "section";
      const count = (taken.get(base) ?? 0) + 1;
      taken.set(base, count);
      const id = count === 1 ? base : `${base}-${count}`;
      node.data = { ...node.data, hProperties: { ...node.data?.hProperties, id } };
      headings.push({ depth: node.depth, id, text: title });
      bodies.push([]);
    } else {
      bodies.at(-1)!.push(text(node));
    }
  }
  return { headings, bodies: bodies.map((parts) => parts.join(" ").replace(/\s+/g, " ").trim()) };
}

/** drawn is every use of a component on a page, wherever it is nested: under a heading, in a step, in a note. */
function drawn(node: MdNode, component: string): MdNode[] {
  return [
    ...(node.name === component && node.type.startsWith("mdxJsx") ? [node] : []),
    ...(node.children ?? []).flatMap((child) => drawn(child, component)),
  ];
}

/** named reads every Shot of a page. */
function named(tree: MdNode): Named[] {
  return drawn(tree, "Shot").map((node) => {
    const attribute = (name: string) => {
      const value = node.attributes?.find((attribute) => attribute.name === name)?.value;
      return typeof value === "string" ? value : "";
    };
    return { name: attribute("name"), pins: attribute("pins").split(" ").filter(Boolean) };
  });
}

/** shotFile is a shot's picture in one scheme: taken at twice its size, and beside it the same picture at its size. */
function shotFile(name: string, scheme: (typeof SCHEMES)[number], density: Density) {
  return path.join(SHOTS_DIR, `${name}-${scheme}${density === 2 ? "" : "-1x"}.webp`);
}

/**
 * pictures are the shots a page names, as the code of its module: each with its size and pins from shots.json, and
 * its files as imports, so the frontend's build hashes and emits them. Only those are built in: a program carries
 * no picture that no page shows.
 */
function pictures(page: string, shots: Named[], built: Density[]) {
  const taken = existsSync(SHOTS_FILE)
    ? (JSON.parse(readFileSync(SHOTS_FILE, "utf8")) as Record<string, Taken>)
    : {};
  const problems = new Set<string>();
  const imports: string[] = [];
  const entries = new Map<string, string>();
  for (const { name, pins } of shots) {
    const shot = taken[name];
    if (!shot) {
      problems.add(`${page}: no shot named "${name}" in shots/shots.json`);
      continue;
    }
    for (const pin of pins) {
      if (!shot.pins?.[pin]) problems.add(`${page}: the shot "${name}" has no pin "${pin}"`);
    }
    if (entries.has(name)) continue;
    const lost = SCHEMES.flatMap((scheme) =>
      built.map((density) => shotFile(name, scheme, density)),
    ).filter((picture) => !existsSync(picture));
    if (lost.length > 0) {
      for (const picture of lost)
        problems.add(`${page}: shots/${path.basename(picture)} is missing`);
      continue;
    }
    const schemes = SCHEMES.map((scheme) => {
      const files = built.map((density) => {
        const local = `shot${imports.length}`;
        const from = `./shots/${path.basename(shotFile(name, scheme, density))}`;
        imports.push(`import ${local} from ${JSON.stringify(from)};`);
        return { local, width: shot.width * density };
      });
      const srcSet = files.map(({ local, width }) => `${local} + " ${width}w"`).join(' + ", " + ');
      return `${scheme}: { src: ${files.at(-1)!.local}, srcSet: ${srcSet} }`;
    });
    const { width, height } = shot;
    const size = JSON.stringify({ width, height, scale: built.at(-1), pins: shot.pins });
    entries.set(name, `${JSON.stringify(name)}: { ...${size}, ${schemes.join(", ")} }`);
  }
  return { imports, shots: `{ ${[...entries.values()].join(", ")} }`, problems: [...problems] };
}

/** searchModule is `virtual:docs/search`: a section for each page's opening and for each of its headings. */
function searchModule(pages: PageSource[], read: (file: string) => MdNode) {
  const sections: Section[] = pages.flatMap((page) => {
    const { headings, bodies } = outline(read(page.file));
    return bodies.map((body, i) => {
      const heading = i === 0 ? undefined : headings[i - 1];
      return {
        id: heading ? `${page.slug}#${heading.id}` : page.slug,
        slug: page.slug,
        page: page.title,
        heading: heading?.text ?? "",
        anchor: heading?.id ?? "",
        text: body,
      };
    });
  });
  return `export const sections = ${JSON.stringify(sections)};`;
}

function remarkOutline() {
  return (tree: MdNode) => {
    outline(tree);
  };
}

/**
 * Options are the MDX packages, passed in by the frontend that builds the docs, since this directory has no
 * node_modules of its own to import them from, and `densities`, the densities of each shot to build in: both
 * where a browser downloads the one its screen needs, 2 alone where the pictures ship inside the program.
 */
type Options = {
  mdx: typeof mdx;
  createProcessor: typeof createProcessor;
  remarkGfm: typeof remarkGfm;
  densities?: Density[];
};

/**
 * docs builds the docs into a frontend: each page an MDX route module that brings what it alone draws, and
 * `virtual:docs/search` the sections the search indexes.
 */
export function docs({ mdx, createProcessor, remarkGfm, densities = [1, 2] }: Options): Plugin[] {
  const built = [...new Set(densities)].sort((a, b) => a - b);
  const parse = (text: string) =>
    createProcessor({ remarkPlugins: [remarkGfm] }).parse(text) as MdNode;
  const read = (file: string) => parse(readFileSync(file, "utf8"));
  const warned = new Set<string>();
  let building = false;
  return [
    {
      name: "docs",
      enforce: "pre",
      config(config, { command }) {
        building = command === "build";
        return {
          resolve: { dedupe: SHARED },
          // Scanned before the first request, as the frontend's own files are: a dependency found late makes the
          // dev server optimize again and reload every open page.
          optimizeDeps: { entries: [path.join(DIR, "ui/*.tsx")] },
          server: {
            fs: { allow: [config.root ?? process.cwd(), DIR] },
          },
        };
      },
      // A shot taken, retaken, or removed while the server runs: the pages that hold the pictures are built again
      // and every open page reloads, once for a run that writes many.
      configureServer(server) {
        let reload: ReturnType<typeof setTimeout> | undefined;
        const retaken = (file: string) => {
          if (!file.startsWith(SHOTS_DIR + path.sep)) return;
          clearTimeout(reload);
          reload = setTimeout(() => {
            for (const { moduleGraph } of Object.values(server.environments)) {
              for (const page of readPages()) {
                const file = page.file.split(path.sep).join("/");
                for (const module of moduleGraph.getModulesByFile(file) ?? [])
                  moduleGraph.invalidateModule(module);
              }
            }
            server.ws.send({ type: "full-reload" });
          }, 200);
        };
        server.watcher.add(DIR);
        server.watcher.on("add", retaken).on("change", retaken).on("unlink", retaken);
      },
      // A name or a pin the pictures lack stops a build, which names every page's at once.
      buildStart() {
        if (!building) return;
        const problems = readPages().flatMap(
          ({ file }) => pictures(path.basename(file), named(read(file)), built).problems,
        );
        if (problems.length > 0) this.error(problems.join("\n"));
      },
      resolveId(id) {
        if (id === SEARCH_MODULE) return RESOLVED + id;
      },
      load(id) {
        if (id !== RESOLVED + SEARCH_MODULE) return;
        this.addWatchFile(PAGES_FILE);
        const pages = readPages();
        for (const page of pages) this.addWatchFile(page.file);
        return searchModule(pages, read);
      },
      // What only one page draws is part of its own module, so no other page loads it: the capability table's
      // import, and `handle`, its headings and pictures, which the layout and Shot read from its route.
      transform(code, id) {
        const file = id.split("?")[0]!;
        if (!file.endsWith(".mdx") || path.relative(DIR, file) !== path.basename(file)) return;
        const tree = parse(code);
        const { headings } = outline(tree);
        const { imports, shots, problems } = pictures(path.basename(file), named(tree), built);
        // While a page is being written, a shot it lacks is left out and drawn as a placeholder, and the server
        // says so once.
        for (const problem of problems) {
          if (!warned.has(problem)) this.warn(problem);
          warned.add(problem);
        }
        if (drawn(tree, TABLE).length > 0)
          imports.push(`import { ${TABLE} } from "./ui/capability-table";`);
        // After the text, so that an error in it names its own line.
        return [
          code,
          imports.join("\n"),
          `export const handle = { headings: ${JSON.stringify(headings)}, shots: ${shots} };`,
        ].join("\n\n");
      },
    },
    {
      enforce: "pre",
      ...(mdx({
        remarkPlugins: [remarkGfm, remarkOutline],
        providerImportSource: path.join(DIR, "ui/components.tsx"),
      }) as Plugin),
    },
  ];
}
