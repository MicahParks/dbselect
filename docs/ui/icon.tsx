import type { IconDefinition } from "@fortawesome/sharp-solid-svg-icons";

export function Icon({ icon, label }: { icon: IconDefinition; label?: string }) {
  const [width, height, , , path] = icon.icon;
  return (
    <svg
      className="docs-icon"
      viewBox={`0 0 ${width} ${height}`}
      role={label ? "img" : undefined}
      aria-label={label}
      aria-hidden={label ? undefined : true}
      focusable="false"
    >
      <path fill="currentColor" d={typeof path === "string" ? path : path.join(" ")} />
    </svg>
  );
}
