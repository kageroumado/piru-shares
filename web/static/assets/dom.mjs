// The only ways this page makes DOM. Text from a session goes in through `textContent`; class
// names, tag names, attribute names and SVG geometry are always written in this page's own code.

import { cssColors } from "./core.mjs";

const SVG_NS = "http://www.w3.org/2000/svg";

/** An HTML element. `className` is a literal from the caller's code; `text` is set as text. */
export function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined && text !== null) node.textContent = text;
  return node;
}

// Geometry and presentation only: no attribute that holds a URL, CSS text or a handler.
const SVG_ATTRIBUTES = new Set([
  "class", "viewBox", "focusable", "aria-hidden", "text-anchor", "d", "x", "y", "x1", "y1", "x2", "y2", "cx", "cy", "r", "width", "height",
]);

/** An SVG element. `attributes` hold geometry and literals from the caller's code. */
export function svg(tag, attributes) {
  const node = document.createElementNS(SVG_NS, tag);
  if (attributes) {
    for (const [name, value] of Object.entries(attributes)) {
      if (!SVG_ATTRIBUTES.has(name)) throw new TypeError(`svg: ${name} is not an attribute this page sets`);
      node.setAttribute(name, String(value));
    }
  }
  return node;
}

/** Appends children, skipping `null` and `false`. Returns the parent. */
export function add(parent, ...children) {
  for (const child of children) if (child) parent.append(child);
  return parent;
}

const P3 = typeof CSS !== "undefined" && CSS.supports("color", "color(display-p3 1 1 1)");

/**
 * Gives a node its substance color as the custom property `--c`. The value is written here from
 * three numbers; a missing or malformed color leaves the stylesheet's neutral in place.
 */
export function paint(node, components) {
  if (!Array.isArray(components) || components.length !== 3 || !components.every((value) => Number.isFinite(value) && value >= 0 && value <= 1)) return node;
  const { srgb, p3 } = cssColors(components);
  node.style.setProperty("--c", P3 ? p3 : srgb);
  return node;
}

/** Text a session wrote: its direction is found from its own first strong character. */
export function sessionText(tag, className, text, language) {
  const node = el(tag, className, text);
  node.dir = "auto";
  if (language) node.lang = language;
  return node;
}
