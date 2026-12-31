import type { ReactNode } from "react";

/**
 * Section is one part of a structure under its head: the eyebrow that names it, which a jump focuses, with how
 * many it lists, then what head puts beside it.
 */
export function Section({
  part,
  headId,
  title,
  count,
  head,
  children,
}: {
  part: string;
  headId: string;
  title: string;
  count?: string;
  head?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <section className="structure-section" data-part={part} aria-labelledby={headId}>
      <div className="section-head">
        <h2 id={headId} className="eyebrow" tabIndex={-1}>
          {title}
          {count !== undefined && <span className="section-count">{count}</span>}
        </h2>
        {head}
      </div>
      {children}
    </section>
  );
}
