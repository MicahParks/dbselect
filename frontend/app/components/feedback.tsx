import "@awesome.me/webawesome-pro/dist/components/spinner/spinner.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useEffect, useState } from "react";

/** Elapsed counts the seconds a wait has lasted, once it has lasted two: a short one needs no number. */
export function Elapsed() {
  const [seconds, setSeconds] = useState(0);
  useEffect(() => {
    const started = Date.now();
    const timer = setInterval(() => setSeconds(Math.floor((Date.now() - started) / 1000)), 500);
    return () => clearInterval(timer);
  }, []);
  return seconds < 2 ? null : <span className="mono">{seconds}s</span>;
}

/**
 * Busy says that something is being waited for, in words, with a spinner and the seconds it has taken: a wait
 * is never a blank. It is a live region, so a screen reader hears it too.
 */
export function Busy({ children, timed = true }: { children: ReactNode; timed?: boolean }) {
  return (
    <span className="busy" role="status">
      <wa-spinner></wa-spinner>
      <span>{children}</span>
      {timed && <Elapsed />}
    </span>
  );
}

/**
 * EmptyState fills a place that has nothing in it yet with what would put something there: an icon, a line
 * that names the state, a sentence, and the actions that end it.
 */
export function EmptyState({
  icon,
  title,
  children,
  actions,
}: {
  icon: IconDefinition;
  title: string;
  children?: ReactNode;
  actions?: ReactNode;
}) {
  return (
    <div className="empty-state enter">
      <FontAwesomeIcon icon={icon} />
      <h2>{title}</h2>
      {children && <p>{children}</p>}
      {actions && <div className="form-actions">{actions}</div>}
    </div>
  );
}
