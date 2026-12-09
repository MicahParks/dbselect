import { type ReactNode, useId } from "react";

/**
 * Step is one numbered step of a page that is followed from its top to its foot: its number in a block, what
 * the step does, at its far side what is true of it now, and under it the controls that do it.
 */
export function Step({
  number,
  title,
  status,
  children,
}: {
  number: number;
  title: string;
  status?: ReactNode;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <section className="step" aria-labelledby={id}>
      <header className="step-head">
        <span className="step-number" aria-hidden="true">
          {number}
        </span>
        <h3 id={id} className="step-title">
          <span className="wa-visually-hidden">Step {number}: </span>
          {title}
        </h3>
        {status && (
          <span className="step-status" role="status">
            {status}
          </span>
        )}
      </header>
      <div className="step-body">{children}</div>
    </section>
  );
}
