import type { Config } from "@react-router/dev/config";

export default {
  // The production build is static assets embedded in the Go binary: index.html is the SPA fallback, and the
  // favicon the one prerendered path.
  ssr: false,
  prerender: ["/favicon.svg"],
} satisfies Config;
