// Screenshots of the page in both themes at desktop and phone width, into web/test/shots/.
//
//   node web/test/shots.mjs            every screen
//   node web/test/shots.mjs evening    only the screens whose name holds "evening"
import { chromium } from "playwright";
import { mkdir } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { base64url, newLink, offlineFragment, seal, vectors } from "./helpers.mjs";
import { evening } from "./demo.mjs";
import { startServer } from "./server.mjs";

const OUT = fileURLToPath(new URL("./shots/", import.meta.url));
const SIZES = { desktop: { width: 1280, height: 900 }, phone: { width: 375, height: 812 } };
// 2026-12-26 21:47 UTC, the start of the clock sessions; the page's clock is pinned after it.
const START = 1798321620;

const server = await startServer();
const publish = (snapshot) => {
  const link = newLink();
  server.put(link.id, seal({ id: link.id, key: link.key, snapshot }));
  return link.href;
};
const vector = vectors.seal[0];
server.put(vector.id, Buffer.from(vector.wireBase64, "base64"));

/** A link whose id answers with `status`. */
const failing = (status) => {
  const link = newLink();
  server.fail(link.id, status);
  return link.href;
};
const wrongKey = `/s/${vector.id}#${base64url(new Uint8Array(32).fill(7))}`;
const newer = publish({ ...evening(), v: 2 });

const screens = [
  { name: "evening-live", path: publish(evening({ startEpoch: START, live: true, upTo: 7500 })), nowOffset: 7500 },
  { name: "evening-rows", path: publish(evening({ startEpoch: START, live: true, upTo: 7500 })), nowOffset: 7500, rows: true },
  { name: "evening-finished", path: publish(evening()) },
  { name: "evening-zh", path: publish(evening()), locale: "zh-CN" },
  { name: "vector-session", path: `/s/${vector.id}#${vector.key}` },
  { name: "offline", path: `/s/#${offlineFragment(evening())}` },
  { name: "opening", path: publish(evening()), hold: true },
  { name: "error-expired", path: `/s/AAAAAAAAAAAAAAAA#${base64url(new Uint8Array(32))}` },
  { name: "error-incomplete", path: `/s/${vector.id}` },
  { name: "error-unreadable", path: wrongKey },
  { name: "error-newer", path: newer },
  { name: "error-too-large", path: failing(413) },
  { name: "error-busy", path: failing(503) },
  { name: "error-offline", path: publish(evening()), abort: true },
];

const only = process.argv[2];
await mkdir(OUT, { recursive: true });
const browser = await chromium.launch();
for (const screen of screens) {
  if (only && !screen.name.includes(only)) continue;
  for (const [size, viewport] of Object.entries(SIZES)) {
    for (const colorScheme of ["dark", "light"]) {
      const context = await browser.newContext({
        viewport, colorScheme, deviceScaleFactor: 2, locale: screen.locale ?? "en-US", timezoneId: "UTC",
        hasTouch: size === "phone", isMobile: size === "phone",
      });
      const page = await context.newPage();
      page.on("console", (message) => {
        if (message.type() === "error") console.log(`  console: ${message.text()}`);
      });
      page.on("pageerror", (error) => console.log(`  error: ${error.message}`));
      if (screen.nowOffset !== undefined) await page.clock.setFixedTime(new Date((START + screen.nowOffset) * 1000));
      if (screen.abort) await page.route("**/api/s/**", (route) => route.abort());
      if (screen.hold) await page.route("**/api/s/**", () => {});
      await page.goto(server.origin + screen.path);
      if (screen.hold) await page.waitForSelector(".status", { state: "visible" });
      else await page.waitForSelector(".session-head, .problem");
      if (screen.rows) await page.getByRole("button", { name: "By substance" }).click();
      const file = `${OUT}${screen.name}-${size}-${colorScheme}.png`;
      await page.screenshot({ path: file, fullPage: true });
      console.log(file);
      await context.close();
    }
  }
}
await browser.close();
await server.close();
