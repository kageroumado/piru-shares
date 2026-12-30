// A link that does not update still learns it was deleted: Back loads the page again, a tab
// restored from the back-forward cache asks for its blob again, and coming back to a tab asks
// again at most once a minute.
import { test, expect, apiRequests } from "./fixture.mjs";
import { evening } from "../demo.mjs";

const MINUTE = 60_000;
const GONE = "This link has expired or was deleted.";

/** Makes the page believe its tab was hidden or shown. */
async function setVisibility(page, state) {
  await page.evaluate((value) => {
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => value });
    document.dispatchEvent(new Event("visibilitychange"));
  }, state);
}

test("the page is never kept, so Back after a deletion shows the link as gone", async ({ page, publish, server, watch }) => {
  const link = publish(evening());
  const first = await page.goto(link.url);
  expect(first.headers()["cache-control"]).toBe("no-store");
  await expect(page.locator(".session-head")).toBeVisible();

  await page.goto(publish(evening()).url);
  await expect(page.locator(".session-head")).toBeVisible();
  server.remove(link.id);
  await page.goBack();
  await expect(page.getByRole("alert")).toHaveText(GONE);
  await expect(page.locator(".timeline")).toHaveCount(0);
  await watch.clean({ allowFailedFetch: true });
});

test("a tab restored from the back-forward cache asks for its blob again", async ({ page, publish, server, watch }) => {
  const link = publish(evening());
  await page.goto(link.url);
  await expect(page.locator(".session-head")).toBeVisible();
  server.remove(link.id);

  // A page shown fresh asks nothing more; one restored from the cache asks at once.
  await page.evaluate(() => dispatchEvent(new PageTransitionEvent("pageshow", { persisted: false })));
  expect(apiRequests(server, link.id)).toHaveLength(1);
  await page.evaluate(() => dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true })));
  await expect(page.getByRole("alert")).toHaveText(GONE);
  expect(apiRequests(server, link.id)).toHaveLength(2);
  await expect(page.locator(".timeline")).toHaveCount(0);
  await watch.clean({ allowFailedFetch: true });
});

test("a link that does not update asks again on coming back to its tab, at most once a minute", async ({ page, publish, server, watch }) => {
  await page.clock.install({ time: new Date("2026-12-27T00:00:00Z") });
  const link = publish(evening());
  await page.goto(link.url);
  await expect(page.locator(".session-head")).toBeVisible();

  // Back within the minute it opened: nothing asked.
  await setVisibility(page, "hidden");
  await setVisibility(page, "visible");
  await page.clock.fastForward(2_000);
  expect(apiRequests(server, link.id)).toHaveLength(1);

  // Back after a minute: asked once, under its tag, and the session stays.
  await setVisibility(page, "hidden");
  await page.clock.fastForward(MINUTE);
  await setVisibility(page, "visible");
  await expect.poll(() => apiRequests(server, link.id).length).toBe(2);
  expect(apiRequests(server, link.id)[1].headers["if-none-match"]).toBeDefined();
  await setVisibility(page, "hidden");
  await setVisibility(page, "visible");
  await page.clock.fastForward(2_000);
  expect(apiRequests(server, link.id)).toHaveLength(2);
  await expect(page.locator(".session-head")).toBeVisible();

  // Deleted while the tab sat in the background: gone when the reader comes back.
  server.remove(link.id);
  await setVisibility(page, "hidden");
  await page.clock.fastForward(5 * MINUTE);
  expect(apiRequests(server, link.id)).toHaveLength(2);
  await setVisibility(page, "visible");
  await expect(page.getByRole("alert")).toHaveText(GONE);
  await expect(page.locator(".timeline")).toHaveCount(0);
  await watch.clean({ allowFailedFetch: true });
});
