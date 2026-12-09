import { type RefObject, useCallback, useEffect, useRef, useState } from "react";

/** Part is one section of a structure, as the bar's way to it names it. */
export interface Part {
  id: string;
  label: string;
  count?: string;
  /** pending is a section that holds a change not yet applied. */
  pending: boolean;
}

/** px is a computed length as a number of pixels, none for a keyword. */
const px = (length: string) => Number.parseFloat(length) || 0;

/** ROUNDING is how far a scroller rests from where it was sent: its offset is a whole number of device pixels. */
const ROUNDING = 1;

/**
 * landing is how far a section's top is from where a jump leaves it: under the scroller's scroll padding and its
 * own scroll margin, the lengths scrollIntoView reads, so the marker and the jump share one line. A line of the
 * marker's own, 32 px down, put a section left at 32.19 behind the one before it.
 */
function landing(scroller: HTMLElement, section: HTMLElement): number {
  const line =
    scroller.getBoundingClientRect().top +
    scroller.clientTop +
    px(getComputedStyle(scroller).scrollPaddingTop);
  return section.getBoundingClientRect().top - px(getComputedStyle(section).scrollMarginTop) - line;
}

/** Jump is a jump's scroll: where it comes to rest, the least it has been from there, and whether it has neared it. */
interface Jump {
  rest: number;
  left: number;
  nearing: boolean;
}

/**
 * useCurrentPart follows which section the scroller shows, and jumps to one. The section shown is the last
 * whose head has reached the line a jump lands it on, and the last of all once the scroller is at its end. A
 * jump marks its own section, which the scroller's end may stop short of that line, and keeps it marked while
 * the scroll runs to its rest and until the customer scrolls away from there.
 */
export function useCurrentPart(
  scroller: RefObject<HTMLDivElement | null>,
  ids: string,
): [string, (part: string) => void] {
  const [current, setCurrent] = useState("");
  const jumped = useRef<Jump | null>(null);
  useEffect(() => {
    const el = scroller.current;
    if (!el) {
      return;
    }
    jumped.current = null;
    let frame = 0;
    const read = () => {
      frame = 0;
      if (jumped.current) {
        return;
      }
      const sections = [...el.querySelectorAll<HTMLElement>("[data-part]")];
      const ended = el.scrollTop > 0 && el.scrollTop + el.clientHeight >= el.scrollHeight - 2;
      const at = ended
        ? sections.at(-1)
        : (sections.filter((s) => landing(el, s) <= ROUNDING).at(-1) ?? sections[0]);
      setCurrent(at?.dataset.part ?? "");
    };
    const later = () => {
      if (frame === 0) {
        frame = requestAnimationFrame(read);
      }
    };
    const onScroll = () => {
      const jump = jumped.current;
      if (jump) {
        const left = Math.abs(el.scrollTop - jump.rest);
        if (left <= jump.left + ROUNDING) {
          jump.nearing ||= left < jump.left;
          jump.left = Math.min(jump.left, left);
          return;
        }
        // Farther before it was ever nearer is the last of a scroll this jump took over, not the customer's.
        if (!jump.nearing) {
          jump.left = left;
          return;
        }
        jumped.current = null;
      }
      later();
    };
    const shown = new ResizeObserver(later);
    shown.observe(el);
    el.addEventListener("scroll", onScroll, { passive: true });
    return () => {
      shown.disconnect();
      el.removeEventListener("scroll", onScroll);
      cancelAnimationFrame(frame);
    };
  }, [scroller, ids]);
  const jump = useCallback(
    (part: string) => {
      const el = scroller.current;
      const section = el?.querySelector<HTMLElement>(`[data-part="${part}"]`);
      if (!el || !section) {
        return;
      }
      const rest = Math.min(
        Math.max(el.scrollTop + landing(el, section), 0),
        el.scrollHeight - el.clientHeight,
      );
      const left = Math.abs(el.scrollTop - rest);
      jumped.current = { rest, left, nearing: left <= ROUNDING };
      setCurrent(part);
      const still = matchMedia("(prefers-reduced-motion: reduce)").matches;
      section.scrollIntoView({ block: "start", behavior: still ? "auto" : "smooth" });
    },
    [scroller],
  );
  return [current, jump];
}

/**
 * StructureJump is the bar's way to each section: its name, how many it lists, and a mark where it holds a
 * pending change. current is the section in sight.
 */
export function StructureJump({
  parts,
  current,
  onJump,
}: {
  parts: Part[];
  current: string;
  onJump: (part: string) => void;
}) {
  return (
    <div className="structure-jump" role="group" aria-label="Sections">
      {parts.map((part) => (
        <button
          key={part.id}
          type="button"
          className="structure-jump-link"
          aria-current={current === part.id ? "true" : undefined}
          onClick={() => onJump(part.id)}
        >
          {part.label}
          {part.count !== undefined && <span className="structure-jump-count">{part.count}</span>}
          {part.pending && <span className="structure-jump-pending" title="Pending changes"></span>}
        </button>
      ))}
    </div>
  );
}
