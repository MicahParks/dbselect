import type {
  CustomCssProperties,
  CustomElements,
} from "@awesome.me/webawesome-pro/dist/custom-elements-jsx.d.ts";

declare module "react" {
  namespace JSX {
    interface IntrinsicElements extends CustomElements {}
  }
  interface CSSProperties extends CustomCssProperties {}
}
