import { faMagnifyingGlassPlus } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassPlus";
import { useEffect, type CSSProperties, type ReactNode } from "react";
import { scale, shots } from "virtual:docs/shots";

import { Icon } from "./icon";
import { useScheme } from "./scheme";

/**
 * Shot is a screenshot of the app as a figure: the picture of the page's scheme in the frame a table has, never
 * drawn larger than it was taken, and opened larger by a click. `alt` says what the picture shows; the children
 * are its caption, what to notice. `pins` names places on the picture, space separated, and numbers them in
 * that order: the caption is then an ordered list, one item a pin.
 */
export function Shot({
  name,
  alt,
  pins = "",
  children,
}: {
  name: string;
  alt: string;
  pins?: string;
  children?: ReactNode;
}) {
  const shot = shots[name];
  const { scheme, darkMedia } = useScheme();

  useEffect(() => {
    void import("@awesome.me/webawesome-pro/dist/components/lightbox/lightbox.js");
  }, []);

  // A picture not taken yet, which stops a build: the page being written shows where it goes.
  if (!shot) {
    return (
      <figure className="docs-shot">
        <div className="docs-shot-frame docs-shot-missing" role="img" aria-label={alt}>
          <code>{name}</code>
          {alt}
        </div>
        {children && <figcaption>{children}</figcaption>}
      </figure>
    );
  }

  const { width, height } = shot;
  const sizes = `(min-width: 60rem) min(${width}px, 46rem), min(${width}px, 100vw)`;
  return (
    <figure className="docs-shot">
      <div className="docs-shot-frame">
        <wa-lightbox label="Screenshot" without-navigation without-counter>
          <wa-lightbox-item
            src={shot[scheme ?? "light"].src}
            width={width * scale}
            height={height * scale}
          >
            <picture>
              <source media={darkMedia} srcSet={shot.dark.srcSet} sizes={sizes} />
              <img
                src={shot.light.src}
                srcSet={shot.light.srcSet}
                sizes={sizes}
                width={width}
                height={height}
                alt={alt}
                loading="lazy"
                decoding="async"
              />
            </picture>
          </wa-lightbox-item>
        </wa-lightbox>
        {pins.split(" ").map((pin, i) => {
          const at = shot.pins?.[pin];
          return (
            at && (
              <span
                key={pin}
                className="docs-pin"
                style={{ "--pin-x": `${at[0]}%`, "--pin-y": `${at[1]}%` } as CSSProperties}
                aria-hidden="true"
              >
                {i + 1}
              </span>
            )
          );
        })}
        <span className="docs-shot-zoom" aria-hidden="true">
          <Icon icon={faMagnifyingGlassPlus} />
          Enlarge
        </span>
      </div>
      {children && <figcaption>{children}</figcaption>}
    </figure>
  );
}
