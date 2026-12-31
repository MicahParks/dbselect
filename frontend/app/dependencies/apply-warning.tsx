import type { ReactNode } from "react";

import { brokenBy } from "./model";
import { LeftBroken } from "./touched-block";
import type { Touched } from "./use-dependents";

interface Warning {
  title: string;
  body: (see?: () => void) => ReactNode;
  quiet?: boolean;
}

/**
 * applyWarning joins what changes leave broken to what an apply asks first, drops being the question it has already.
 * An apply never waits for the list, so one pressed before it is read is asked with that said.
 */
export function applyWarning(touched: Touched, drops: Warning | undefined): Warning | undefined {
  if (!touched.asked) {
    return drops;
  }
  const broken = touched.reading ? [] : brokenBy(touched.all);
  const { title, body } = drops ?? { title: "Apply", body: undefined };
  return {
    title: broken.length > 0 ? `Apply and leave ${broken.length} broken` : title,
    quiet: !drops && broken.length === 0 && !touched.reading,
    body: (see) => (
      <>
        {body?.(see)}
        <LeftBroken broken={broken} />
        {touched.reading ? (
          <p className="stage-note">What uses these is still being read.</p>
        ) : touched.error ? (
          <p className="stage-note">
            What uses these could not be read, so what breaks is not known.
          </p>
        ) : (
          !drops &&
          broken.length === 0 && (
            <p className="stage-note">Nothing was found that these changes leave broken.</p>
          )
        )}
      </>
    ),
  };
}
