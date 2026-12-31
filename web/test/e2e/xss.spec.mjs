// A session whose every string is an attack: nothing runs, nothing the page did not intend is
// in the DOM, and the CSP has nothing to report.
import { test, expect } from "./fixture.mjs";
import { evening } from "../demo.mjs";
import { offlineFragment } from "../helpers.mjs";
import { MARKDOWN_PAYLOADS, PAYLOADS } from "../payloads.mjs";
import { normalizeSnapshot, sessionMarkdown, tripReportMarkdown } from "../../static/assets/core.mjs";

/** Fields whose value picks one of a fixed set; the second pass leaves them valid. */
const ENUMERATIONS = new Set(["kind", "timeMode", "severity", "model", "lang"]);

/** Replaces every string in `value` (but the top-level `kind`) with a payload from `payloads`, each numbered. */
function poison(value, { keepEnumerations, payloads = PAYLOADS }) {
  let count = 0;
  const walk = (node, key, depth) => {
    if (typeof node === "string") {
      if (depth === 1 && key === "kind") return node;
      if (keepEnumerations && ENUMERATIONS.has(key)) return node;
      count++;
      return `${payloads[count % payloads.length]} #${count}`;
    }
    if (Array.isArray(node)) return node.map((item) => walk(item, key, depth + 1));
    if (node !== null && typeof node === "object") {
      return Object.fromEntries(Object.entries(node).map(([name, item]) => [name, walk(item, name, depth + 1)]));
    }
    return node;
  };
  return walk(value, null, 0);
}

const ALLOWED_TAGS = new Set([
  "html", "head", "meta", "title", "link", "script", "body", "header", "main", "footer", "section", "div", "span", "p", "a",
  "h1", "h2", "strong", "button", "ul", "ol", "li", "table", "thead", "tbody", "tr", "th", "td", "img",
  "svg", "g", "path", "circle", "rect", "line", "text",
]);
const ALLOWED_IDS = new Set(["main", "theme", "theme-glyph", "foot-note", "foot-estimate", "get-piru", "shared-from"]);
const STYLE = /^(--c: (rgb\(\d+ \d+ \d+\)|color\(display-p3 [\d.]+ [\d.]+ [\d.]+\));|top: [\d.]+px;)$/;

/** Asserts the DOM holds only what the renderer builds. */
async function expectIntendedDOM(page, origin) {
  const dom = await page.evaluate(() => {
    const all = [...document.querySelectorAll("*")];
    return {
      tags: [...new Set(all.map((node) => node.localName))],
      ids: all.map((node) => node.id).filter(Boolean),
      handlers: all.flatMap((node) => node.getAttributeNames().filter((name) => name.toLowerCase().startsWith("on"))),
      styles: all.map((node) => node.getAttribute("style")).filter((value) => value !== null),
      classes: [...new Set(all.flatMap((node) => [...node.classList]))],
      links: [...document.querySelectorAll("a, [href], [src], [action], [formaction], [srcdoc], [data]")].map((node) => ({
        tag: node.localName,
        href: node.getAttribute("href"),
        src: node.getAttribute("src"),
        rel: node.getAttribute("rel"),
        other: ["action", "formaction", "srcdoc", "data"].filter((name) => node.hasAttribute(name)),
      })),
      scripts: [...document.scripts].map((node) => node.getAttribute("src")),
      images: [...document.images].map((node) => node.getAttribute("src")),
      stylesheets: document.styleSheets.length,
    };
  });
  for (const tag of dom.tags) expect(ALLOWED_TAGS.has(tag), `unexpected <${tag}>`).toBe(true);
  for (const id of dom.ids) expect(ALLOWED_IDS.has(id), `unexpected id ${id}`).toBe(true);
  expect(dom.handlers).toEqual([]);
  for (const style of dom.styles) expect(style).toMatch(STYLE);
  for (const name of dom.classes) expect(name).toMatch(/^[a-z][a-z0-9-]*$/);
  expect(dom.scripts).toEqual(["/s/assets/share.mjs"]);
  // The one image is the brand icon the page's own markup holds.
  expect(dom.images).toEqual(["/s/assets/piru.avif"]);
  expect(dom.stylesheets).toBe(1);
  for (const link of dom.links) {
    expect(link.other).toEqual([]);
    if (link.tag === "script" || link.tag === "img") continue;
    expect(link.src).toBeNull();
    if (link.tag === "link") {
      expect(link.href).toMatch(/^\/s\/assets\/[a-z.]+$/);
    } else {
      expect(link.tag).toBe("a");
      expect(new URL(link.href, origin).protocol).toBe("https:");
      expect(link.rel).toContain("noopener");
      expect(link.rel).toContain("noreferrer");
    }
  }
  return dom;
}

/** Uses the page the way a reader does, so anything waiting on an event gets its chance. */
async function exercise(page) {
  const chart = page.locator(".chart");
  if (await chart.isVisible()) {
    const box = await chart.boundingBox();
    for (const fraction of [0.1, 0.5, 0.9]) await page.mouse.move(box.x + box.width * fraction, box.y + box.height / 2);
    await page.mouse.down();
    await page.mouse.up();
    await chart.focus();
    for (const key of ["ArrowRight", "End", "Home", "PageUp"]) await page.keyboard.press(key);
    const rows = page.getByRole("button", { name: "By substance" });
    if (await rows.isVisible()) await rows.click();
  }
  for (const button of await page.locator("button.entry-time").all()) await button.click();
  for (const node of await page.locator("a, button, [tabindex]").all()) await node.hover({ force: true }).catch(() => {});
  for (let i = 0; i < 30; i++) await page.keyboard.press("Tab");
  await page.getByRole("button", { name: "Copy as Markdown" }).click();
  await page.locator("#theme").click();
}

for (const keepEnumerations of [false, true]) {
  test(`hostile strings stay text (${keepEnumerations ? "enumerations valid" : "every string"})`, async ({ page, publish, watch, server }) => {
    const base = evening({ startEpoch: Math.floor(Date.now() / 1000) - 3600, live: true });
    const snapshot = poison(base, { keepEnumerations });
    // Colors as CSS text, and links of every scheme.
    snapshot.doses[0].color = "red;background:url(https://evil.example/c)";
    snapshot.doses[1].color = ["1", "0", "0"];
    snapshot.lanes[0].color = "</style><script>window.__xss.push('color')</script>";
    snapshot.lanes[1].color = { r: 1, g: 0, b: 0 };
    snapshot.pkFindings = [
      "javascript:window.__xss.push('href')", "JAVASCRIPT:window.__xss.push('href')", " javascript:window.__xss.push('href')",
      "data:text/html,<script>parent.__xss.push('data')</script>", "http://evil.example/", "//evil.example/", "vbscript:x",
      'https://example.org/"onmouseover="window.__xss.push(\'quote\')', "https://example.org/'><script>window.__xss.push('q2')</script>",
    ].map((url, index) => ({ ...snapshot.pkFindings[0], subject: `${PAYLOADS[index]} finding`, source: { label: `${PAYLOADS[index + 3]} source`, url } }));

    const link = publish(snapshot);
    await page.goto(link.url);
    await expect(page.locator(".session-head")).toBeVisible();

    // The title is the payload, letter for letter, as text.
    await expect(page.locator("h1")).toHaveText(snapshot.title);
    await expect(page.locator(".entry-name").first()).toHaveText(snapshot.doses[0].name);
    await expect(page.locator(".note-text").first()).toHaveText(snapshot.notes[0].text);
    await expect(page.locator(".warning-detail").first()).toHaveText(snapshot.classWarnings[0].detail);

    const dom = await expectIntendedDOM(page, server.origin);
    // Of the nine source URLs only the two https ones became links, with the href the URL parser gave back.
    const sources = dom.links.filter((item) => item.tag === "a" && !/^https:\/\/(piruapp\.com\/|kagerou\.glass\/get\/piru\/)/.test(item.href));
    expect(sources.map((item) => new URL(item.href).hostname)).toEqual(["example.org", "example.org"]);
    for (const item of sources) expect(item.href).not.toMatch(/["<> ]/);
    await expect(page.locator("a.source")).toHaveCount(2);
    for (const anchor of await page.locator("a.source").all()) await expect(anchor).toHaveAttribute("rel", "noopener noreferrer nofollow");

    await exercise(page);
    await expectIntendedDOM(page, server.origin);
    await watch.clean();
  });
}

test("hostile strings stay text in an offline link", async ({ page, watch, server }) => {
  const snapshot = poison(evening(), { keepEnumerations: true });
  snapshot.notes = snapshot.notes.slice(0, 2);
  await page.goto(`${server.origin}/s/#${offlineFragment(snapshot)}`);
  await expect(page.locator("h1")).toHaveText(snapshot.title);
  await expectIntendedDOM(page, server.origin);
  await exercise(page);
  await watch.clean();
});

test("what is copied is the session's text, escaped so that Markdown makes nothing of it", async ({ page, publish, watch, context, browserName }) => {
  test.skip(browserName !== "chromium", "reading the clipboard back needs Chromium's permission");
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  const snapshot = poison(evening(), { keepEnumerations: true, payloads: [...MARKDOWN_PAYLOADS, ...PAYLOADS] });
  snapshot.title = "![](https://tracker.example/x)";
  const model = normalizeSnapshot(snapshot);
  await page.goto(publish(snapshot).url);

  // Each button is held by place: both say Copied while their labels overlap in time.
  const [copyMarkdown, copyReport] = [page.locator(".actions .button").nth(0), page.locator(".actions .button").nth(1)];
  await expect(copyMarkdown).toHaveText("Copy as Markdown");
  await copyMarkdown.click();
  await expect(copyMarkdown).toHaveText("Copied");
  const markdown = await page.evaluate(() => navigator.clipboard.readText());
  expect(markdown).toBe(sessionMarkdown(model));
  expect(markdown.split("\n")[0]).toBe("# \\!\\[\\](https://tracker.example/x)");
  expect(markdown).toContain("*Model estimates. Individual clearance varies. Not medical advice.*");

  await expect(copyReport).toHaveText("Copy as Trip Report");
  await copyReport.click();
  await expect(copyReport).toHaveText("Copied");
  const report = await page.evaluate(() => navigator.clipboard.readText());
  expect(report).toBe(tripReportMarkdown(model));
  expect(report).toContain("_Not medical advice. A record of one session, written with Piru._");

  for (const text of [markdown, report]) {
    expect(text.replace(/<br>/g, "")).not.toMatch(/<|(?<!\\)!\[|(?<!\\)\]\((?!https:\/\/)/);
  }
  await watch.clean();
});

test("a color is only ever three numbers the page wrote itself", async ({ page, publish, watch }) => {
  const snapshot = evening();
  const colors = [
    "red", "#E05A8E", [1, 0, 0, 1], [1, 0], ["1", "0", "0"], [null, 0, 0], { 0: 1, 1: 0, 2: 0, length: 3 }, null,
    "url(https://evil.example/c)", "red;--mark:url(https://evil.example/c)", [1e999, 0, 0],
  ];
  snapshot.doses = colors.map((color, index) => ({ ...snapshot.doses[0], name: `Bad ${index}`, tSec: index * 600, color }));
  snapshot.doses.push({ ...snapshot.doses[0], name: "Clamped", tSec: 9000, color: [2, -1, 0.5] });
  snapshot.doses.push({ ...snapshot.doses[0], name: "Valid", tSec: 9600, color: [0.878, 0.353, 0.557] });
  snapshot.lanes = [];
  snapshot.eliminations = [];
  await page.goto(publish(snapshot).url);
  await expect(page.locator(".entry-dose")).toHaveCount(colors.length + 2);

  const marks = await page.locator(".entry-dose .entry-mark").evaluateAll((nodes) =>
    nodes.map((node) => ({ style: node.getAttribute("style"), drawn: getComputedStyle(node).backgroundColor })),
  );
  const neutral = marks[0].drawn;
  for (const mark of marks.slice(0, colors.length)) {
    expect(mark.style).toBeNull();
    expect(mark.drawn).toBe(neutral);
  }
  expect(marks[colors.length].style).toBe("--c: color(display-p3 1.0000 0.0000 0.5000);");
  expect(marks[colors.length + 1].style).toBe("--c: color(display-p3 0.8780 0.3530 0.5570);");
  expect(marks[colors.length + 1].drawn).not.toBe(neutral);
  await watch.clean();
});

test("a string handed to a markup sink throws, where the browser enforces Trusted Types", async ({ page, publish }) => {
  await page.goto(publish(evening()).url);
  await expect(page.locator(".entry-dose").first()).toBeVisible();
  const outcome = await page.evaluate(() => {
    if (typeof trustedTypes === "undefined") return "unsupported";
    const probe = document.createElement("div");
    try {
      probe.innerHTML = "<b>markup</b>";
      return "assigned";
    } catch (error) {
      return error.name;
    }
  });
  test.skip(outcome === "unsupported", "this browser has no Trusted Types");
  expect(outcome).toBe("TypeError");
});
