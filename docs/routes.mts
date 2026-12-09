import groups from "./pages.json";

import { pageFile } from "./vite.mts";

type Entry = { path?: string; index?: boolean; file: string; children?: Entry[] };

/** docsRoutes is `/docs` and a route per page, `layout` and `dir` (this directory) relative to the app directory. */
export function docsRoutes(layout: string, dir: string): Entry {
  return {
    path: "docs",
    file: layout,
    children: groups.flatMap((group) =>
      group.pages.map(({ slug }) => {
        const file = `${dir}/${pageFile(slug)}`;
        return slug ? { path: slug, file } : { index: true, file };
      }),
    ),
  };
}
