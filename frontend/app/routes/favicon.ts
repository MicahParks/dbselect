import { faDatabase } from "@fortawesome/sharp-solid-svg-icons/faDatabase";

const [WIDTH, HEIGHT, , , PATH] = faDatabase.icon;
const SIZE = Math.max(WIDTH, HEIGHT);
const D = typeof PATH === "string" ? PATH : PATH.join(" ");

const SVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${SIZE} ${SIZE}"><style>path{fill:#0071ec}@media (prefers-color-scheme:dark){path{fill:#6eb3ff}}</style><path transform="translate(${(SIZE - WIDTH) / 2} ${(SIZE - HEIGHT) / 2})" d="${D}"/></svg>`;

export function loader() {
  return new Response(SVG, { headers: { "Content-Type": "image/svg+xml" } });
}
