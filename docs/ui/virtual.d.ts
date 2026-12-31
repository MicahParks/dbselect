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
