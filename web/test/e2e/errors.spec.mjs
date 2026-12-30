// Each way a link can fail shows its one sentence and nothing of a session.
import { deflateRawSync } from "node:zlib";
import { test, expect, apiRequests } from "./fixture.mjs";
import { evening } from "../demo.mjs";
import { base64url, frameOf, newLink, seal, sealFrame, vectors } from "../helpers.mjs";

const SENTENCES = {
  notFound: "This link has expired or was deleted.",
  incomplete: "This link is incomplete. Copy the whole link, including everything after the #.",
  unreadable: "This link can't be opened. Its key is wrong or its data is damaged.",
  newer: "This session was made by a newer Piru than this page can read.",
  tooLarge: "This session is too large to open.",
  offline: "Couldn't reach the server. Check your connection and try again.",
  busy: "The server is busy. Try again in a minute.",
};

async function expectProblem(page, sentence) {
  await expect(page.getByRole("alert")).toHaveText(sentence);
  await expect(page.locator(".session-head, .timeline, .entries")).toHaveCount(0);
  await expect(page.locator("#main")).toHaveText(new RegExp(`^${sentence.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}(Try Again)?$`));
}

test("a link that is gone", async ({ page, server, watch }) => {
  const link = newLink();
  await page.goto(server.origin + link.href);
  await expectProblem(page, SENTENCES.notFound);
  await expect(page.getByRole("button", { name: "Try Again" })).toHaveCount(0);
  await watch.clean({ allowFailedFetch: true });
});

test("links with a missing or malformed id or key ask nothing of the server", async ({ page, server, publish, watch }) => {
  const link = publish(evening());
  const key = base64url(link.key);
  const cases = [
    `/s/${link.id}`,
    `/s/${link.id}#`,
    `/s/${link.id}#${key.slice(0, 30)}`,
    `/s/${link.id}#${key}AAAA`,
    `/s/${link.id}#${key.slice(0, 20)}*${key.slice(21)}`,
    `/s/#${key}`,
    "/s/",
    "/s/#v1:",
    "/s/#v1:not*base64",
  ];
  // A path that is not an id is not the page at all: the server has nothing there.
  for (const path of [`/s/${link.id.slice(0, 15)}#${key}`, `/s/${link.id}x#${key}`]) {
    expect((await page.goto(server.origin + path)).status()).toBe(404);
  }
  for (const path of cases) {
    const before = server.requests.filter((request) => request.path.startsWith("/api/")).length;
    await page.goto(server.origin + path);
    await expectProblem(page, SENTENCES.incomplete);
    expect(server.requests.filter((request) => request.path.startsWith("/api/")).length, path).toBe(before);
  }
  await watch.clean({ allowFailedFetch: true });
});

test("a wrong key or damaged data", async ({ page, server, publish, watch }) => {
  const link = publish(evening());
  const wrongKey = Uint8Array.from(link.key);
  wrongKey[5] ^= 1;
  await page.goto(`${server.origin}/s/${link.id}#${base64url(wrongKey)}`);
  await expectProblem(page, SENTENCES.unreadable);

  const damaged = newLink();
  const wire = Buffer.from(seal({ id: damaged.id, key: damaged.key, snapshot: evening() }));
  wire[wire.length - 20] ^= 0x80;
  server.put(damaged.id, wire);
  await page.goto(server.origin + damaged.href);
  await expectProblem(page, SENTENCES.unreadable);

  // A blob sealed for one id does not open under another.
  const moved = newLink();
  server.put(moved.id, seal({ id: link.id, key: moved.key, snapshot: evening() }));
  await page.goto(server.origin + moved.href);
  await expectProblem(page, SENTENCES.unreadable);

  for (const body of [Buffer.alloc(0), Buffer.from("<html><script>window.__xss.push('body')</script>"), wire.subarray(0, 4124)]) {
    const short = newLink();
    server.put(short.id, body);
    await page.goto(server.origin + short.href);
    await expectProblem(page, SENTENCES.unreadable);
  }

  for (const snapshot of [{ ...evening(), kind: "something-else" }, [1, 2, 3], "text", null]) {
    const other = publish(snapshot);
    await page.goto(other.url);
    await expectProblem(page, SENTENCES.unreadable);
  }
  await watch.clean();
});

test("a session from a newer Piru", async ({ page, server, publish, watch }) => {
  await page.goto(publish({ ...evening(), v: 2 }).url);
  await expectProblem(page, SENTENCES.newer);

  const link = newLink();
  const wire = Buffer.from(seal({ id: link.id, key: link.key, snapshot: evening() }));
  wire[0] = 0x02;
  server.put(link.id, wire);
  await page.goto(server.origin + link.href);
  await expectProblem(page, SENTENCES.newer);

  await page.goto(`${server.origin}/s/#v2:AAAA`);
  await expectProblem(page, SENTENCES.newer);
  await watch.clean();
});

test("a session too large to open", async ({ page, server, watch }) => {
  // 8 MiB of zeros deflate to a few kilobytes: a valid seal whose contents pass the ceiling.
  const bomb = newLink();
  const deflated = deflateRawSync(Buffer.alloc(8 << 20), { level: 9 });
  server.put(bomb.id, sealFrame({ id: bomb.id, key: bomb.key, frame: frameOf(deflated) }));
  await page.goto(server.origin + bomb.href);
  await expectProblem(page, SENTENCES.tooLarge);

  const long = newLink();
  server.put(long.id, Buffer.alloc(200_000, 1));
  await page.goto(server.origin + long.href);
  await expectProblem(page, SENTENCES.tooLarge);

  await page.goto(`${server.origin}/s/#v1:${base64url(deflated)}`);
  await expectProblem(page, SENTENCES.tooLarge);
  expect(await page.evaluate(() => performance.memory?.usedJSHeapSize ?? 0)).toBeLessThan(200 << 20);
  await watch.clean();
});

test("a server that can't be reached, then can", async ({ page, publish, watch }) => {
  const link = publish(evening());
  await page.route("**/api/s/*", (route) => route.abort("connectionrefused"));
  await page.goto(link.url);
  await expectProblem(page, SENTENCES.offline);
  await page.unroute("**/api/s/*");
  await page.getByRole("button", { name: "Try Again" }).click();
  await expect(page.locator("h1")).toHaveText("Saturday at the lake");
  await watch.clean({ allowFailedFetch: true });
});

test("a server that is busy, or redirects, is not followed or trusted", async ({ page, server, watch }) => {
  for (const status of [429, 500, 503]) {
    const link = newLink();
    server.fail(link.id, status, "<script>window.__xss.push('error body')</script>");
    await page.goto(server.origin + link.href);
    await expectProblem(page, SENTENCES.busy);
    await expect(page.getByRole("button", { name: "Try Again" })).toBeVisible();
  }

  for (const location of ["https://evil.example/blob", "/s/assets/share.css"]) {
    const link = newLink();
    server.fail(link.id, 302, "", { Location: location });
    await page.goto(server.origin + link.href);
    await expectProblem(page, SENTENCES.offline);
  }
  await watch.clean({ allowFailedFetch: true });
});

test("pasting the rest of the link into the address bar opens it", async ({ page, server, watch }) => {
  const vector = vectors.seal[0];
  server.put(vector.id, Buffer.from(vector.wireBase64, "base64"));
  await page.goto(`${server.origin}/s/${vector.id}`);
  await expectProblem(page, SENTENCES.incomplete);
  await page.evaluate((key) => {
    location.hash = key;
  }, vector.key);
  await expect(page.locator("h1")).toHaveText("Saturday session");
  expect(apiRequests(server, vector.id).length).toBeGreaterThan(0);
  // The fragment stays in the address bar, so the tab can be reloaded or its link copied.
  expect(new URL(page.url()).hash).toBe(`#${vector.key}`);
  await watch.clean();
});

test("a key with the sentence's punctuation still on it opens", async ({ page, server, watch }) => {
  const vector = vectors.seal[0];
  server.put(vector.id, Buffer.from(vector.wireBase64, "base64"));
  await page.goto(`${server.origin}/s/${vector.id}#${vector.key}.`);
  await expect(page.locator("h1")).toHaveText("Saturday session");
  await watch.clean();
});
