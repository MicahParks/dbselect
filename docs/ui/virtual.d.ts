declare module "virtual:docs/pages" {
  export type Heading = { depth: 2 | 3; id: string; text: string };
  export type DocsPage = { slug: string; title: string; description: string; headings: Heading[] };
  export type DocsGroup = { group: string; pages: DocsPage[] };
  export const groups: DocsGroup[];
}

declare module "virtual:docs/search" {
  export type Section = {
    id: string;
    slug: string;
    page: string;
    heading: string;
    anchor: string;
    text: string;
  };
  export const sections: Section[];
}

declare module "virtual:docs/shots" {
  /** Picture is a shot in one scheme: `src` its largest file built in, `srcSet` every file built in by its width. */
  export type Picture = { src: string; srcSet: string };
  /** Shot is a screenshot a page names: its size in CSS pixels, its pins by percent of the picture, its files. */
  export type Shot = {
    width: number;
    height: number;
    pins?: Record<string, [number, number]>;
    light: Picture;
    dark: Picture;
  };
  /** scale is how many of `src`'s pixels draw one CSS pixel: the largest density built in. */
  export const scale: number;
  export const shots: Record<string, Shot | undefined>;
}
