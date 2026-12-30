// The phase marks, drawn to match the app's table in Shared/DosePhaseGlyph.swift: come-up is an
// arrow up and right, peak a sun, offset an arrow down and right, afterglow a moon with stars,
// ended a check in a circle, and a moon with z's where the dose's end is about sleep. Onset has
// no mark.

import { svg } from "./dom.mjs";

const MOON = "M12.4 10.3A5.4 5.4 0 1 1 6 3.4a4.5 4.5 0 0 0 6.4 6.9Z";

const SHAPES = {
  comeup: [["path", { d: "M4.5 11.5l7-7M6 4.5h5.5V10" }]],
  peak: [
    ["circle", { cx: 8, cy: 8, r: 2.8, class: "glyph-solid" }],
    ["path", { d: "M8 1.6v1.5M8 12.9v1.5M1.6 8h1.5M12.9 8h1.5M3.5 3.5l1.05 1.05M11.45 11.45l1.05 1.05M3.5 12.5l1.05-1.05M11.45 4.55l1.05-1.05" }],
  ],
  offset: [["path", { d: "M4.5 4.5l7 7M11.5 6v5.5H6" }]],
  afterglow: [["path", { d: MOON }], ["path", { d: "M11.2 1.9v2.6M9.9 3.2h2.6M14 5.9v1.6M13.2 6.7h1.6" }]],
  ended: [["circle", { cx: 8, cy: 8, r: 6 }], ["path", { d: "M5.3 8.3l1.9 1.9 3.6-4" }]],
  sleep: [["path", { d: MOON }], ["path", { d: "M9.6 2h2.6L9.6 4.8h2.6M13 6.2h1.7L13 8.1h1.7" }]],
};

/** The mark for a phase (`comeup`, `peak`, `offset`, `afterglow`, `ended`, `sleep`), or `null`. */
export function phaseGlyph(kind) {
  if (!Object.hasOwn(SHAPES, kind)) return null;
  const root = svg("svg", { viewBox: "0 0 16 16", class: "glyph", "aria-hidden": "true", focusable: "false" });
  for (const [tag, attributes] of SHAPES[kind]) root.append(svg(tag, attributes));
  return root;
}
