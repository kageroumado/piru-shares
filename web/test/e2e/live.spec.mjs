// A live link asks the server again with If-None-Match, updates in place, and stops asking
// when the session is no longer live, the window has passed, or the link is gone.
import { test, expect, apiRequests, livePill } from "./fixture.mjs";
import { evening } from "../demo.mjs";

// 2026-12-26 21:47 UTC; the page's clock starts 2 h 05 min into the session.
const START = 1798321620;
const NOW = (START + 7500) * 1000;
const MINUTE = 60_000;

const live = (changes = {}) => ({ ...evening({ startEpoch: START, live: true }), ...changes });

/** Opens a link with the page's clock under the test's control. */
async function open(page, url) {
  await page.clock.install({ time: new Date(NOW) });
  await page.goto(url);
  await expect(page.locator(".session-head")).toBeVisible();
}

/** Makes the page believe its tab was hidden or shown. */
async function setVisibility(page, state) {
  await page.evaluate((value) => {
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => value });
    document.dispatchEvent(new Event("visibilitychange"));
  }, state);
}

test("polls every minute with If-None-Match and changes nothing on 304", async ({ page, publish, server, watch }) => {
  const link = publish(live());
  await open(page, link.url);
  await expect(livePill(page)).toBeVisible();
  await expect(page.getByRole("button", { name: "Refresh" })).toBeVisible();
  expect(apiRequests(server, link.id)).toHaveLength(1);
  expect(apiRequests(server, link.id)[0].headers["if-none-match"]).toBeUndefined();

  await page.evaluate(() => {
    document.querySelector(".timeline").kept = true;
  });
  await page.clock.fastForward(59_000);
  expect(apiRequests(server, link.id)).toHaveLength(1);
  await page.clock.fastForward(2_000);
  await expect.poll(() => apiRequests(server, link.id).length).toBe(2);
  const second = apiRequests(server, link.id)[1];
  expect(second.headers["if-none-match"]).toMatch(/^"[A-Za-z0-9_-]{16}"$/);
  expect(second.headers.cookie).toBeUndefined();
  expect(second.headers.referer).toBeUndefined();

  await page.clock.fastForward(MINUTE);
  await expect.poll(() => apiRequests(server, link.id).length).toBe(3);
  await expect(page.locator("h1")).toHaveText("Saturday at the lake");
  expect(await page.evaluate(() => document.querySelector(".timeline").kept)).toBe(true);
  await watch.clean();
});

test("a changed session replaces the one on screen, keeping the cursor, layout and focus", async ({ page, publish, server, watch }) => {
  const link = publish(live());
  await open(page, link.url);
  await page.getByRole("button", { name: "By substance" }).click();
  const chart = page.getByRole("slider");
  await chart.focus();
  await page.keyboard.press("Home");
  for (let i = 0; i < 6; i++) await page.keyboard.press("ArrowRight");
  const cursor = await chart.getAttribute("aria-valuenow");
  expect(Number(cursor)).toBeGreaterThan(0);
  await page.evaluate(() => {
    document.querySelector(".timeline").kept = true;
  });
  await expect(page.locator(".entry")).toHaveCount(9);

  const next = live({ title: "Saturday at the lake, later" });
  next.notes.push({ tSec: 7400, kind: "observation", text: "Added while the page was open.", shulgin: 3, mood: 2, energy: 1, social: 2,
    worked: null, descriptors: [], heartRate: 88 });
  publish(next, link);
  await page.clock.fastForward(MINUTE);

  await expect(page.locator("h1")).toHaveText("Saturday at the lake, later");
  await expect(page.locator(".entry")).toHaveCount(10);
  await expect(page.getByText("Added while the page was open.")).toBeVisible();
  expect(await chart.getAttribute("aria-valuenow")).toBe(cursor);
  await expect(page.getByRole("button", { name: "By substance" })).toHaveAttribute("aria-pressed", "true");
  await expect(chart).toBeFocused();
  expect(await page.evaluate(() => document.querySelector(".timeline").kept)).toBe(true);

  // The next question carries the new blob's tag, and gets a 304.
  const before = apiRequests(server, link.id);
  await page.clock.fastForward(MINUTE);
  await expect.poll(() => apiRequests(server, link.id).length).toBe(before.length + 1);
  const tags = apiRequests(server, link.id).map((request) => request.headers["if-none-match"]);
  expect(tags.at(-1)).not.toBe(tags.at(-2));
  await watch.clean();
});

test("Refresh asks at once and says what it found", async ({ page, publish, server, watch }) => {
  const link = publish(live());
  await open(page, link.url);
  await page.getByRole("button", { name: "Refresh" }).click();
  await expect(page.locator(".refresh-note")).toHaveText("Up to date");
  expect(apiRequests(server, link.id)).toHaveLength(2);
  expect(apiRequests(server, link.id)[1].headers["if-none-match"]).toBeDefined();

  publish(live({ title: "A newer copy" }), link);
  await page.getByRole("button", { name: "Refresh" }).click();
  await expect(page.locator("h1")).toHaveText("A newer copy");
  await expect(page.locator(".refresh-note")).toHaveText("Updated");

  server.fail(link.id, 503);
  await page.getByRole("button", { name: "Refresh" }).click();
  await expect(page.locator(".refresh-note")).toHaveText("Couldn't refresh");
  await expect(page.locator("h1")).toHaveText("A newer copy");
  await watch.clean({ allowFailedFetch: true });
});

test("a hidden tab does not ask; coming back asks once", async ({ page, publish, server, watch }) => {
  const link = publish(live());
  await open(page, link.url);
  await setVisibility(page, "hidden");
  await page.clock.fastForward(5 * MINUTE);
  expect(apiRequests(server, link.id)).toHaveLength(1);

  await setVisibility(page, "visible");
  await expect.poll(() => apiRequests(server, link.id).length).toBe(2);
  expect(apiRequests(server, link.id)[1].headers["if-none-match"]).toBeDefined();

  // Flicking back and forth inside ten seconds asks nothing more.
  await setVisibility(page, "hidden");
  await setVisibility(page, "visible");
  await page.clock.fastForward(2_000);
  expect(apiRequests(server, link.id)).toHaveLength(2);
  await watch.clean();
});

test("polling ends when the session is no longer live", async ({ page, publish, server, watch }) => {
  const link = publish(live());
  await open(page, link.url);
  publish(live({ isLive: false, title: "Ended" }), link);
  await page.clock.fastForward(MINUTE);
  await expect(page.locator("h1")).toHaveText("Ended");
  await expect(livePill(page)).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Refresh" })).toHaveCount(0);
  const asked = apiRequests(server, link.id).length;
  await page.clock.fastForward(10 * MINUTE);
  expect(apiRequests(server, link.id)).toHaveLength(asked);
  await watch.clean();
});

test("polling ends 19 hours after the hour the link was published", async ({ page, publish, server, watch }) => {
  const publishedHourEpoch = Math.floor(NOW / 1000 / 3600) * 3600 - 18 * 3600;
  const link = publish(live({ publishedHourEpoch }));
  await open(page, link.url);
  await expect(livePill(page)).toBeVisible();
  await page.clock.fastForward(MINUTE);
  await expect.poll(() => apiRequests(server, link.id).length).toBe(2);

  await page.clock.fastForward(3600_000);
  await expect(livePill(page)).toHaveCount(0);
  const asked = apiRequests(server, link.id).length;
  await page.clock.fastForward(10 * MINUTE);
  expect(apiRequests(server, link.id)).toHaveLength(asked);
  await watch.clean();
});

test("a link past its window, or one that does not update, is never polled", async ({ page, publish, server, watch }) => {
  const stale = publish(live({ publishedHourEpoch: Math.floor(NOW / 1000) - 20 * 3600 }));
  await open(page, stale.url);
  await expect(livePill(page)).toHaveCount(0);
  await page.clock.fastForward(5 * MINUTE);
  expect(apiRequests(server, stale.id)).toHaveLength(1);

  for (const changes of [{ autoUpdate: false }, { isLive: false }]) {
    const link = publish(live(changes));
    await page.goto(link.url);
    await expect(page.locator(".session-head")).toBeVisible();
    await expect(page.getByRole("button", { name: "Refresh" })).toHaveCount(0);
    await page.clock.fastForward(5 * MINUTE);
    expect(apiRequests(server, link.id)).toHaveLength(1);
  }
  await watch.clean();
});

test("a link deleted while open takes the session off the screen", async ({ page, publish, server, watch }) => {
  const link = publish(live());
  await open(page, link.url);
  server.remove(link.id);
  await page.clock.fastForward(MINUTE);
  await expect(page.getByRole("alert")).toHaveText("This link has expired or was deleted.");
  await expect(page.locator(".timeline")).toHaveCount(0);
  const asked = apiRequests(server, link.id).length;
  await page.clock.fastForward(5 * MINUTE);
  expect(apiRequests(server, link.id)).toHaveLength(asked);
  await watch.clean({ allowFailedFetch: true });
});

test("the Now line moves with the clock and the cursor follows it until moved", async ({ page, publish, watch }) => {
  const link = publish(live());
  await open(page, link.url);
  await expect(page.locator(".scrub-offset")).toHaveText("T+2:05");
  await expect(page.locator(".now-label")).toHaveText("Now");
  await page.clock.fastForward(10 * MINUTE);
  await expect(page.locator(".scrub-offset")).toHaveText("T+2:15");

  await page.getByRole("slider").focus();
  await page.keyboard.press("Home");
  await expect(page.locator(".scrub-offset")).toHaveText("T+0:00");
  await page.clock.fastForward(10 * MINUTE);
  await expect(page.locator(".scrub-offset")).toHaveText("T+0:00");
  await watch.clean();
});
