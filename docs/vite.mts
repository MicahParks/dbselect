import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import type { createProcessor } from "@mdx-js/mdx";
import type mdx from "@mdx-js/rollup";
import type remarkGfm from "remark-gfm";
import type { Plugin } from "vite";

import type { DocsGroup, DocsPage, Heading } from "virtual:docs/pages";
import type { Section } from "virtual:docs/search";
import type { Shot } from "virtual:docs/shots";

const DIR = path.dirname(fileURLToPath(import.meta.url));
const PAGES_FILE = path.join(DIR, "pages.json");
const SHOTS_DIR = path.join(DIR, "shots");
const SHOTS_FILE = path.join(SHOTS_DIR, "shots.json");
const PAGES_MODULE = "virtual:docs/pages";
const SEARCH_MODULE = "virtual:docs/search";
const SHOTS_MODULE = "virtual:docs/shots";
const MODULES = [PAGES_MODULE, SEARCH_MODULE, SHOTS_MODULE];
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

/** Listed is a group as pages.json holds it: its pages without the headings read from them. */
type Listed = { group: string; pages: Omit<DocsPage, "headings">[] };

type PageSource = Listed["pages"][number] & { file: string };

/** Outline is a page as its MDX is read: its headings, the text under each (the first is before any), its shots. */
type Outline = ReturnType<typeof outline> & { shots: Named[] };

export function pageFile(slug: string) {
  return `${slug || "index"}.mdx`;
}

function readPages(): Listed[] {
  return JSON.parse(readFileSync(PAGES_FILE, "utf8")) as Listed[];
}

function sources(groups: Listed[]): PageSource[] {
  return groups.flatMap((group) =>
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

/** named reads every Shot of a page, wherever it is nested: under a heading, in a step, in a note. */
function named(node: MdNode, found: Named[] = []): Named[] {
  if (node.name === "Shot" && node.type.startsWith("mdxJsx")) {
    const attribute = (name: string) => {
      const value = node.attributes?.find((attribute) => attribute.name === name)?.value;
      return typeof value === "string" ? value : "";
    };
    found.push({ name: attribute("name"), pins: attribute("pins").split(" ").filter(Boolean) });
  }
  for (const child of node.children ?? []) named(child, found);
  return found;
}

/** shotFile is a shot's picture in one scheme: taken at twice its size, and beside it the same picture at its size. */
function shotFile(name: string, scheme: (typeof SCHEMES)[number], density: Density) {
  return path.join(SHOTS_DIR, `${name}-${scheme}${density === 2 ? "" : "-1x"}.webp`);
}

/**
 * shotsModule is `virtual:docs/shots`: each shot a page names, with its size and pins from shots.json and its
 * pictures as imports, so the frontend's build hashes and emits them. Only those are built in: a program carries
 * no picture that no page shows.
 */
function shotsModule(pages: { file: string; shots: Named[] }[], built: Density[]) {
  const taken = existsSync(SHOTS_FILE)
    ? (JSON.parse(readFileSync(SHOTS_FILE, "utf8")) as Record<string, Taken>)
    : {};
  const problems = new Set<string>();
  const imports: string[] = [];
  const entries = new Map<string, string>();
  for (const { file, shots } of pages) {
    for (const { name, pins } of shots) {
      const shot = taken[name];
      if (!shot) {
        problems.add(`${file}: no shot named "${name}" in shots/shots.json`);
        continue;
      }
      for (const pin of pins) {
        if (!shot.pins?.[pin]) problems.add(`${file}: the shot "${name}" has no pin "${pin}"`);
      }
      if (entries.has(name)) continue;
      const lost = SCHEMES.flatMap((scheme) =>
        built.map((density) => shotFile(name, scheme, density)),
      ).filter((picture) => !existsSync(picture));
      if (lost.length > 0) {
        for (const picture of lost)
          problems.add(`${file}: shots/${path.basename(picture)} is missing`);
        continue;
      }
      const pictures = SCHEMES.map((scheme) => {
        const files = built.map((density) => {
          const local = `shot${imports.length}`;
          const from = shotFile(name, scheme, density).split(path.sep).join("/");
          imports.push(`import ${local} from ${JSON.stringify(from)};`);
          return { local, width: shot.width * density };
        });
        const srcSet = files
          .map(({ local, width }) => `${local} + " ${width}w"`)
          .join(' + ", " + ');
        return `${scheme}: { src: ${files.at(-1)!.local}, srcSet: ${srcSet} }`;
      });
      const { width, height } = shot;
      entries.set(
        name,
        `${JSON.stringify(name)}: { ...${JSON.stringify({ width, height, pins: shot.pins })}, ${pictures.join(", ")} }`,
      );
    }
  }
  const code = [
    ...imports,
    `export const scale = ${built.at(-1)};`,
    `export const shots = { ${[...entries.values()].join(", ")} };`,
  ].join("\n");
  return { code, problems: [...problems] };
}

/** pagesModule is `virtual:docs/pages`: the page list, each page with its headings. */
function pagesModule(groups: Listed[], outlines: Map<string, Outline>) {
  const withHeadings: DocsGroup[] = groups.map((group) => ({
    ...group,
    pages: group.pages.map((page) => ({ ...page, headings: outlines.get(page.slug)!.headings })),
  }));
  return `export const groups = ${JSON.stringify(withHeadings)};`;
}

/** searchModule is `virtual:docs/search`: a section for each page's opening and for each of its headings. */
function searchModule(pages: PageSource[], outlines: Map<string, Outline>) {
  const sections: Section[] = pages.flatMap((page) => {
    const { headings, bodies } = outlines.get(page.slug)!;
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
 * docs builds the docs into a frontend: each page an MDX route module, `virtual:docs/pages` the nav with every
 * page's headings, `virtual:docs/search` the sections the search indexes, and `virtual:docs/shots` the pictures
 * the pages name.
 */
export function docs({ mdx, createProcessor, remarkGfm, densities = [1, 2] }: Options): Plugin[] {
  const built = [...new Set(densities)].sort((a, b) => a - b);
  const read = (file: string): Outline => {
    const tree = createProcessor({ remarkPlugins: [remarkGfm] }).parse(
      readFileSync(file, "utf8"),
    ) as MdNode;
    return { ...outline(tree), shots: named(tree) };
  };
  let building = false;
  let warned = "";
  return [
    {
      enforce: "pre",
      ...(mdx({
        remarkPlugins: [remarkGfm, remarkOutline],
        providerImportSource: path.join(DIR, "ui/components.tsx"),
      }) as Plugin),
    },
    {
      name: "docs",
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
      // A shot taken, retaken, or removed while the server runs: the module that holds the pictures is built
      // again and every open page reloads, once for a run that writes many.
      configureServer(server) {
        let reload: ReturnType<typeof setTimeout> | undefined;
        const retaken = (file: string) => {
          if (!file.startsWith(SHOTS_DIR + path.sep)) return;
          clearTimeout(reload);
          reload = setTimeout(() => {
            for (const environment of Object.values(server.environments)) {
              const module = environment.moduleGraph.getModuleById(RESOLVED + SHOTS_MODULE);
              if (module) environment.moduleGraph.invalidateModule(module);
            }
            server.ws.send({ type: "full-reload" });
          }, 200);
        };
        server.watcher.add(DIR);
        server.watcher.on("add", retaken).on("change", retaken).on("unlink", retaken);
      },
      resolveId(id) {
        if (MODULES.includes(id)) return RESOLVED + id;
      },
      load(id) {
        const module = id.startsWith(RESOLVED) ? id.slice(RESOLVED.length) : "";
        if (!MODULES.includes(module)) return;
        this.addWatchFile(PAGES_FILE);
        const groups = readPages();
        const pages = sources(groups);
        for (const page of pages) this.addWatchFile(page.file);
        const outlines = new Map(pages.map((page) => [page.slug, read(page.file)]));
        if (module === PAGES_MODULE) return pagesModule(groups, outlines);
        if (module === SEARCH_MODULE) return searchModule(pages, outlines);
        const { code, problems } = shotsModule(
          pages.map((page) => ({
            file: path.basename(page.file),
            shots: outlines.get(page.slug)!.shots,
          })),
          built,
        );
        // A name or a pin the pictures lack stops a build. While a page is being written its shot is left
        // out, the page draws a placeholder for it, and the server says so once.
        const said = problems.join("\n");
        if (said !== "" && building) this.error(said);
        if (said !== "" && said !== warned) this.warn(said);
        warned = said;
        return code;
      },
    },
  ];
}
