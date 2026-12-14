/**
 * Web Awesome's folds, wa-details and wa-tree-item, animate their height with no fill, and set the height they end
 * at only once the animation's promise has settled. In between, an input event hit-tests the fold at the height it
 * started from: a click pressed on an opening fold's content is released on whatever the closed fold leaves under
 * the pointer, and is lost. Each fold's animation is held at its last frame until the fold has set its own height.
 */
const parts: Record<string, string> = { "wa-details": ".body", "wa-tree-item": ".children" };

function partOf(e: Event): Element | null | undefined {
  const fold = e.composedPath()[0];
  if (!(fold instanceof Element)) return undefined;
  const selector = parts[fold.localName];
  return selector ? fold.shadowRoot?.querySelector(selector) : undefined;
}

function hold(e: Event) {
  const part = partOf(e);
  if (!part) return;
  // The fold starts its animation once the event has been dispatched.
  queueMicrotask(() => {
    const animations = part.getAnimations();
    const latest = animations.pop();
    for (const earlier of animations) earlier.cancel();
    latest?.effect?.updateTiming({ fill: "forwards" });
  });
}

function release(e: Event) {
  const part = partOf(e);
  if (!part) return;
  for (const animation of part.getAnimations()) animation.cancel();
}

const holds = ["wa-show", "wa-hide", "wa-expand", "wa-collapse"];
const releases = ["wa-after-show", "wa-after-hide", "wa-after-expand", "wa-after-collapse"];

/** holdFoldMotion keeps every fold at its last frame until it settles, and returns what stops it. */
export function holdFoldMotion(): () => void {
  for (const type of holds) document.addEventListener(type, hold, true);
  for (const type of releases) document.addEventListener(type, release, true);
  return () => {
    for (const type of holds) document.removeEventListener(type, hold, true);
    for (const type of releases) document.removeEventListener(type, release, true);
  };
}
