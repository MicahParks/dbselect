import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import type { MDXComponents } from "mdx/types";

import Builds from "../../../LICENSES/LicenseRef-Hypoxia-Builds-1.0.0.md";
import Commercial from "../../../LICENSES/LicenseRef-Hypoxia-Commercial-1.0.0.md";
import FreeTrial from "../../../LICENSES/LicenseRef-PolyForm-Free-Trial-1.0.0.md";
import Noncommercial from "../../../LICENSES/PolyForm-Noncommercial-1.0.0.md";

/** LicenseName is a license compiled into the app: one dbSelect runs under, or the Builds license. */
export type LicenseName = "noncommercial" | "free-trial" | "commercial" | "builds";

const TEXTS = {
  noncommercial: { title: "PolyForm Noncommercial License 1.0.0", Text: Noncommercial },
  "free-trial": { title: "PolyForm Free Trial License 1.0.0", Text: FreeTrial },
  commercial: { title: "Hypoxia Commercial License 1.0.0", Text: Commercial },
  builds: { title: "Hypoxia Builds License 1.0.0", Text: Builds },
};

// The texts are compiled into the app, whose shell opens only dbselect.app addresses: a link is shown as its words.
// The summary names the license, so its own title is left out, and its headings follow the dialog's own.
const COMPONENTS: MDXComponents = {
  a: ({ children }) => <span>{children}</span>,
  h1: () => null,
  h2: ({ children }) => <h3 className="wa-heading-s">{children}</h3>,
  h3: ({ children }) => <h4 className="wa-heading-xs">{children}</h4>,
};

/** LicenseText is a license's full text, folded under its name: a long one scrolls in its fold, by key too. */
export function LicenseText({ license }: { license: LicenseName }) {
  const { title, Text } = TEXTS[license];
  return (
    <wa-details className="license-text">
      <span slot="summary">{title}</span>
      <div className="license-text-body" role="group" aria-label={title} tabIndex={0}>
        <Text components={COMPONENTS} />
      </div>
    </wa-details>
  );
}
