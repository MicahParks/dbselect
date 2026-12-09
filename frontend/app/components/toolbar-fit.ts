/** FitItem is one thing a toolbar holds, as wide as it was last drawn. */
export interface FitItem {
  id: string;
  width: number;
  /** keep orders what leaves first: the lowest. Infinity never leaves. */
  keep: number;
}

/**
 * fitting is the tools a toolbar moves under More so the rest fit its room: none while everything fits and
 * nothing lives under More, else the least kept, one at a time, until what is left fits beside More.
 */
export function fitting({
  room,
  gap,
  more,
  alwaysMore,
  items,
}: {
  /** room is the width the tools have with More not drawn. */
  room: number;
  gap: number;
  /** more is More's own width. */
  more: number;
  /** alwaysMore is whether More is drawn whatever fits, since a tool lives there. */
  alwaysMore: boolean;
  items: FitItem[];
}): Set<string> {
  const span = (shown: FitItem[]) =>
    shown.reduce((sum, item) => sum + item.width, 0) + gap * Math.max(shown.length - 1, 0);
  const folded = new Set<string>();
  if (!alwaysMore && span(items) <= room) {
    return folded;
  }
  const left = room - more - gap;
  const leaving = items
    .filter((item) => Number.isFinite(item.keep))
    .sort((a, b) => a.keep - b.keep);
  let shown = items;
  for (const item of leaving) {
    if (span(shown) <= left) {
      break;
    }
    folded.add(item.id);
    shown = shown.filter((other) => other.id !== item.id);
  }
  return folded;
}
