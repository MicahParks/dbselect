import { mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { createProcessor } from "@mdx-js/mdx";
import mdx from "@mdx-js/rollup";
import { reactRouter } from "@react-router/dev/vite";
import remarkGfm from "remark-gfm";
import type { Plugin, UserConfig } from "vite";

import { docs } from "../docs/vite.mts";

const remoteImport = /@import\s+(?:url\(\s*)?["']?https?:\/\/[^;]*;/g;
const remoteReference = /(?:@import|url\()\s*["']?(?:https?:)?\/\//;
const stylesheet = /\.css(?:\?|$)/;

// The app must work with no network. Web Awesome's themes @import their fonts from a CDN, which app.css replaces
// with the bundled ones, so those imports are removed; a stylesheet that still loads from another host fails the build.
function offlineCss(): Plugin {
  return {
    name: "offline-css",
    enforce: "pre",
    transform(code, id) {
      if (stylesheet.test(id)) return code.replace(remoteImport, "");
    },
    generateBundle(_, bundle) {
      for (const file of Object.values(bundle)) {
        if (
          file.type === "asset" &&
          file.fileName.endsWith(".css") &&
          remoteReference.test(String(file.source))
        ) {
          this.error(`${file.fileName} loads from another host`);
        }
      }
    },
  };
}

// The npm packages the client build takes code, styles, or fonts from, each with its license and notice files, into
// build/third-party.json, which the desktop app's notices are made from.
function thirdParty(): Plugin {
  const roots = new Set<string>();
  const add = (file: string) => {
    const at = file.lastIndexOf("/node_modules/");
    if (at < 0) return;
    const [first = "", second = ""] = file.slice(at + "/node_modules/".length).split("/");
    roots.add(
      file.slice(0, at) + "/node_modules/" + (first.startsWith("@") ? `${first}/${second}` : first),
    );
  };
  return {
    name: "third-party",
    apply: "build",
    transform(_, id) {
      if (this.environment.name === "client") add(id.replace(/^\0/, "").replace(/\?.*$/s, ""));
    },
    generateBundle(_, bundle) {
      if (this.environment.name !== "client") return;
      for (const file of Object.values(bundle)) {
        if (file.type === "asset")
          for (const name of file.originalFileNames) add(path.resolve(import.meta.dirname, name));
      }
      const packages = [...roots].map((root) => {
        const { name, version, license } = JSON.parse(
          readFileSync(path.join(root, "package.json"), "utf8"),
        );
        const files = readdirSync(root)
          .filter((file) => /^(licen[cs]e|copying|notice)/i.test(file))
          .sort()
          .map((file) => ({ name: file, text: readFileSync(path.join(root, file), "utf8") }));
        return { name, version, license: license ?? "", files };
      });
      packages.sort((a, b) => a.name.localeCompare(b.name));
      mkdirSync(path.join(import.meta.dirname, "build"), { recursive: true });
      writeFileSync(
        path.join(import.meta.dirname, "build/third-party.json"),
        JSON.stringify(packages),
      );
    },
  };
}

export default {
  // Each checkout and worktree keeps its own: a worktree shares the checkout's node_modules, and two servers
  // rewriting one cache there load a component twice, which leaves it undefined.
  cacheDir: ".vite",
  // The docs' pictures ship inside the binary and are never downloaded: only the sharper of each is built in.
  plugins: [
    offlineCss(),
    thirdParty(),
    ...docs({ mdx, createProcessor, remarkGfm, densities: [2] }),
    reactRouter(),
  ],
  resolve: {
    tsconfigPaths: true,
  },
  // Every dependency is bundled before the first request: one found later makes the dev server optimize again and
  // reload the page mid-load.
  optimizeDeps: {
    entries: ["app/**/*.{ts,tsx}"],
  },
  server: {
    port: 5179,
    strictPort: true,
    // The License dialog compiles in the license texts, which are the repository's.
    fs: { allow: [fileURLToPath(new URL("../LICENSES", import.meta.url))] },
    proxy: {
      // Connect RPCs of every service, including the streaming ones, go to the dev build's -ui listener. The MCP
      // server is on a listener of its own, at the address the AI clients settings page shows.
      "/dbselect.v1.": {
        target: process.env.BACKEND_URL ?? "http://localhost:7431",
      },
    },
  },
} satisfies UserConfig;
