// What ships, read as text: the page keeps to what its Content-Security-Policy allows and to
// the ways of writing DOM that cannot turn a session's text into markup.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFile, readdir } from "node:fs/promises";
import { fileURLToPath } from "node:url";

const STATIC = fileURLToPath(new URL("../static/", import.meta.url));
const read = (name) => readFile(STATIC + name, "utf8");
const assets = await readdir(`${STATIC}assets`);
const scripts = assets.filter((name) => name.endsWith(".mjs"));

/** Source with comments and string contents removed, so a rule reads code and not prose. */
function code(source) {
  return source
    .replace(/\/\*[\s\S]*?\*\//g, "")
    .replace(/(^|[^:])\/\/.*$/gm, "$1");
}

test("what ships is the page, its modules, one stylesheet and the site's icons", () => {
  assert.deepEqual(assets.slice().sort(), [
    "core.mjs", "dom.mjs", "favicon.ico", "favicon.png", "glyphs.mjs", "piru.avif", "share.css", "share.mjs", "strings.mjs", "timeline.mjs", "touch.png", "view.mjs",
  ]);
});

test("no script writes markup, evaluates text, or stores anything", async () => {
  const banned = [
    [/\binnerHTML\b/, "innerHTML"],
    [/\bouterHTML\b/, "outerHTML"],
    [/\binsertAdjacentHTML\b/, "insertAdjacentHTML"],
    [/\bdocument\.write/, "document.write"],
    [/\bcreateContextualFragment\b/, "createContextualFragment"],
    [/\bDOMParser\b/, "DOMParser"],
    [/\bsetHTML(Unsafe)?\b/, "setHTML"],
    [/\bsrcdoc\b/, "srcdoc"],
    [/\beval\s*\(/, "eval"],
    [/\bnew\s+Function\b/, "new Function"],
    [/\bset(Timeout|Interval)\s*\(\s*["'`]/, "a timer given text"],
    [/\bcssText\b/, "cssText"],
    [/\binsertRule\b/, "insertRule"],
    [/\bCSSStyleSheet\b/, "CSSStyleSheet"],
    [/\blocalStorage\b/, "localStorage"],
    [/\bsessionStorage\b/, "sessionStorage"],
    [/\bindexedDB\b/, "indexedDB"],
    [/\bdocument\.cookie\b/, "document.cookie"],
    [/\bcaches\b/, "caches"],
    [/\bserviceWorker\b/, "serviceWorker"],
    [/\bsendBeacon\b/, "sendBeacon"],
    [/\bXMLHttpRequest\b/, "XMLHttpRequest"],
    [/\bWebSocket\b/, "WebSocket"],
    [/\bEventSource\b/, "EventSource"],
    [/\bimportScripts\b|\bnew\s+Worker\b/, "a worker"],
    [/\bhistory\.(pushState|replaceState)\b/, "history state"],
    [/\bconsole\./, "console"],
    [/\bpostMessage\b/, "postMessage"],
    [/\bwindow\.open\b|\blocation\.(href|assign|replace)\b/, "navigation"],
    [/\bimport\s*\(/, "dynamic import"],
  ];
  for (const name of scripts) {
    const source = code(await read(`assets/${name}`));
    for (const [pattern, what] of banned) assert.ok(!pattern.test(source), `${name} uses ${what}`);
  }
});

test("the only request is for the share's own blob", async () => {
  let fetches = 0;
  for (const name of scripts) {
    const source = code(await read(`assets/${name}`));
    for (const match of source.matchAll(/\bfetch\s*\(([^,)]*)/g)) {
      fetches++;
      assert.equal(name, "share.mjs");
      assert.equal(match[1].trim(), "`/api/s/${id}`");
    }
    // Modules come from beside the importing file, and no URL of another site is built in code.
    for (const match of source.matchAll(/\bfrom\s+["']([^"']+)["']/g)) assert.match(match[1], /^\.\/[a-z]+\.mjs$/);
    for (const match of source.matchAll(/["'`](https?:)?\/\/[^"'`\s]+/g)) {
      assert.ok(["\"http://www.w3.org/2000/svg\"".slice(0, match[0].length)].includes(match[0]) || match[0].startsWith('"http://www.w3.org/2000/svg'), `${name}: ${match[0]}`);
    }
  }
  assert.equal(fetches, 1);
});

test("of an answer's headers the page reads only the entity tag", async () => {
  // A change is known by its ETag; the server's hour-rounded times are never shown or compared.
  for (const name of scripts) {
    const source = code(await read(`assets/${name}`));
    for (const match of source.matchAll(/\.headers\.get\(\s*([^)]*)\)/g)) assert.equal(match[1].trim(), '"ETag"', `${name}: ${match[0]}`);
    assert.ok(!/X-Share-/i.test(source), `${name} reads an X-Share header`);
  }
});

test("attributes that carry a URL or CSS are never set from a variable", async () => {
  for (const name of scripts) {
    const source = code(await read(`assets/${name}`));
    // setAttribute takes a literal name, and never one that holds a URL, CSS or a handler.
    for (const match of source.matchAll(/\.setAttribute(?:NS)?\(\s*([^,]+),/g)) {
      const attribute = match[1].trim();
      if (name === "dom.mjs" && attribute === "name") continue;
      assert.match(attribute, /^"(role|aria-[a-z]+|cx|cy|x|x1|x2|viewBox|width|height|visibility|text-anchor)"$/, `${name}: setAttribute(${attribute})`);
    }
    // A style is written one property at a time, to a property this page names.
    for (const match of source.matchAll(/\.style\.([A-Za-z]+)\s*(\(|=)?/g)) {
      assert.equal(match[1], "setProperty", `${name}: style.${match[1]}`);
    }
    for (const match of source.matchAll(/\.style\.setProperty\(\s*([^,]+),/g)) assert.match(match[1].trim(), /^"(--c|top)"$/);
    for (const match of source.matchAll(/\.(href|src|action|formAction)\s*=[^=]/g)) {
      assert.equal(`${name}.${match[1]}`, "view.mjs.href");
    }
    assert.ok(!/\.className\s*=\s*[^";]*\b(item|dose|note|model|entry|snapshot|json)\./.test(source), `${name} sets a class from session data`);
  }
  // The one link's address is whatever the URL check returned.
  const view = code(await read("assets/view.mjs"));
  const links = [...view.matchAll(/^.*\.href\s*=.*$/gm)].map((match) => match[0].trim());
  assert.deepEqual(links, ["link.href = href;"]);
  assert.match(view, /const href = item\.source\.url === null \? null : httpsURL\(item\.source\.url\);/);
  assert.match(view, /link\.rel = "noopener noreferrer nofollow";/);
});

test("the page has nothing inline and loads only its own assets", async () => {
  const html = await read("index.html");
  assert.ok(!/<style[\s>]/i.test(html));
  assert.ok(!/\sstyle\s*=/i.test(html));
  assert.ok(!/\son[a-z]+\s*=/i.test(html));
  assert.ok(!/javascript:/i.test(html));
  assert.ok(!/data:/i.test(html));
  const scriptTags = [...html.matchAll(/<script\b([^>]*)>([\s\S]*?)<\/script>/gi)];
  assert.equal(scriptTags.length, 1);
  assert.match(scriptTags[0][1], /type="module"/);
  assert.match(scriptTags[0][1], /src="\/s\/assets\/share\.mjs"/);
  assert.equal(scriptTags[0][2].trim(), "");

  for (const match of html.matchAll(/\b(?:src|href|action|poster|data|srcset)="([^"]*)"/g)) {
    const url = match[1];
    // Links a reader follows away from the page: piruapp.com and Get Piru's three stores.
    if (url === "https://piruapp.com/" || /^https:\/\/kagerou\.glass\/get\/piru\/(ios|android|mac)\?from=share$/.test(url)) continue;
    assert.match(url, /^\/s\/assets\/[a-z.]+$/, url);
    assert.ok(assets.includes(url.slice("/s/assets/".length)), `${url} does not exist`);
  }
  assert.match(html, /<meta name="robots" content="noindex, nofollow, noarchive">/);
  assert.match(html, /<meta name="referrer" content="no-referrer">/);
  assert.match(html, /<title>Shared Piru Session<\/title>/);
  assert.ok(!/og:image|twitter:image/.test(html));
  assert.ok(!/<base\b|<form\b|<iframe\b|<object\b|<embed\b/i.test(html));
});

test("the stylesheet and the icons reach for nothing outside themselves", async () => {
  const css = await read("assets/share.css");
  assert.ok(!/@import/i.test(css));
  assert.ok(!/url\(/i.test(css));
  assert.ok(!/@font-face/i.test(css));
  assert.ok(!/expression\(|behavior:|-moz-binding/i.test(css));
  assert.ok(!/#[0-9a-f]{3,8}\b/i.test(css), "colors are written in oklch");
  // Each icon is the raster its name says, so none can carry markup or script.
  const head = async (name, length) => (await readFile(`${STATIC}assets/${name}`)).subarray(0, length);
  assert.deepEqual([...(await head("favicon.ico", 4))], [0, 0, 1, 0]);
  for (const name of ["favicon.png", "touch.png"]) assert.deepEqual([...(await head(name, 8))], [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a], name);
  assert.equal((await head("piru.avif", 12)).subarray(4).toString("latin1"), "ftypavif");
});

test("nothing that ships uses the words the product does not say", async () => {
  for (const name of ["index.html", ...assets.map((asset) => `assets/${asset}`)]) {
    assert.ok(!/harm[ -]reduction/i.test(await read(name)), name);
  }
});
