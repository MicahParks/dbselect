// Writes desktop/THIRD-PARTY-NOTICES.txt, which every installer ships in its resources (`just notices`): the license
// and notice files of the Go toolchain's standard library and of each Go module the release binary links on Linux,
// Windows, or macOS, then of each npm package in the built web UI, which its build lists in
// frontend/build/third-party.json. Electron's and Chromium's are electron-builder's own.
import { execFileSync } from "node:child_process";
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

const app = path.resolve(import.meta.dirname, "..");
const licenseFile = /^(licen[cs]e|copying|notice)/i;
const rule = "=".repeat(80);

// npm packages that publish no license file, and the texts from their repositories, in desktop/notices/.
const fromRepository = {
  "@bufbuild/protobuf": ["protobuf-es.LICENSE", "protobuf-google.LICENSE"],
  "@connectrpc/connect": ["connect-es.LICENSE"],
  "@connectrpc/connect-web": ["connect-es.LICENSE"],
};

// What the app's own code was ported from, which no package manager knows of.
const ported = [
  {
    title: "Jackcess and Jackcess Encrypt 5",
    lines: ["License: Apache-2.0", "Ported to Go in internal/accessfile, and changed"],
    files: ["jackcess.NOTICE", "jackcess.LICENSE"],
  },
  {
    title: "mssql-extension (https://github.com/hugr-lab/mssql-extension)",
    lines: ["License: MIT", "Ported to Go in internal/bakfile, in part, and changed"],
    files: ["mssql-extension.LICENSE"],
  },
];

function texts(dir) {
  return readdirSync(dir)
    .filter((file) => licenseFile.test(file))
    .sort()
    .map((file) => readFileSync(path.join(dir, file), "utf8"));
}

function kept(file) {
  return readFileSync(path.join(import.meta.dirname, "notices", file), "utf8");
}

function entry(title, lines, bodies) {
  return [rule, title, ...lines, rule, "", ...bodies.map((body) => body.trimEnd() + "\n")].join(
    "\n",
  );
}

const modules = new Map();
for (const goos of ["linux", "windows", "darwin"]) {
  const out = execFileSync(
    "go",
    [
      "list",
      "-deps",
      "-f",
      "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{with .Replace}}\t{{.Path}}\t{{.Version}}{{end}}{{end}}{{end}}",
      "./cmd/dbselect",
    ],
    { cwd: app, encoding: "utf8", env: { ...process.env, GOOS: goos, CGO_ENABLED: "0" } },
  );
  for (const line of out.split("\n").filter(Boolean)) {
    const [module, version, dir, source = module, sourceVersion = version] = line.split("\t");
    modules.set(module, { module, version, dir, source, sourceVersion });
  }
}

const sections = [];
const goroot = execFileSync("go", ["env", "GOROOT"], { encoding: "utf8" }).trim();
const goVersion = execFileSync("go", ["env", "GOVERSION"], { encoding: "utf8" }).trim();
sections.push(entry(`Go standard library ${goVersion}`, [], texts(goroot)));

for (const { module, version, dir, source, sourceVersion } of [...modules.values()].sort((a, b) =>
  a.module.localeCompare(b.module),
)) {
  const bodies = texts(dir);
  if (bodies.length === 0) throw new Error(`${module} ${version}: no license file in ${dir}`);
  const lines = source === module ? [] : [`Built from ${source} ${sourceVersion}`];
  if (bodies.some((body) => body.includes("Mozilla Public License"))) {
    const escaped = source.replace(/[A-Z]/g, (c) => "!" + c.toLowerCase());
    lines.push(`Source code: https://proxy.golang.org/${escaped}/@v/${sourceVersion}.zip`);
  }
  sections.push(entry(`${module} ${version}`, lines, bodies));
}

for (const { title, lines, files } of ported) {
  sections.push(entry(title, lines, files.map(kept)));
}

const bundled = JSON.parse(readFileSync(path.join(app, "frontend/build/third-party.json"), "utf8"));
for (const { name, version, license, files } of bundled) {
  let bodies = files.map((file) => file.text);
  if (bodies.length === 0) {
    const own = fromRepository[name];
    if (!own)
      throw new Error(
        `${name} ${version}: no license file; add its text to desktop/notices/ and to fromRepository`,
      );
    bodies = own.map(kept);
  }
  sections.push(entry(`${name} ${version} (npm)`, license ? [`License: ${license}`] : [], bodies));
}

const head =
  "dbSelect includes the third-party software below, each with its license and notice files. Electron's and " +
  "Chromium's ship with the app in LICENSE.electron.txt and LICENSES.chromium.html.\n";
writeFileSync(
  path.join(import.meta.dirname, "THIRD-PARTY-NOTICES.txt"),
  [head, ...sections].join("\n"),
);
console.log(
  `wrote desktop/THIRD-PARTY-NOTICES.txt: ${modules.size} Go modules, ${bundled.length} npm packages`,
);
