// The page against the real piru-shares binary, which embeds web/static: a share is created,
// opened, updated and revoked through the binary's own API while Chromium and WebKit watch.
//
//   go build -o /tmp/piru-shares ./cmd/piru-shares
//   node web/test/binary.mjs /tmp/piru-shares
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { chromium, webkit } from "playwright";
import { base64url, newLink, seal, vectors } from "./helpers.mjs";
import { evening } from "./demo.mjs";
import { PAGE_HEADERS } from "./server.mjs";

const binary = process.argv[2];
if (!binary) {
  console.error("usage: node web/test/binary.mjs <path to the piru-shares binary>");
  process.exit(2);
}

const freePort = () =>
  new Promise((resolve) => {
    const probe = createServer();
    probe.listen(0, "127.0.0.1", () => {
      const { port } = probe.address();
      probe.close(() => resolve(port));
    });
  });

const data = await mkdtemp(join(tmpdir(), "piru-shares-"));
const origin = `http://127.0.0.1:${await freePort()}`;
// No proof of work: this server is reachable from this machine only, for the length of the run.
const child = spawn(binary, ["-data", data, "-listen", new URL(origin).host, "-pow-bits", "0", "-min-free", "1MiB"], { stdio: ["ignore", "ignore", "pipe"] });
let log = "";
child.stderr.on("data", (chunk) => (log += chunk));

/** A share on the binary: `put` creates it the first time and replaces its blob after. */
function share(link = newLink()) {
  const bearer = `Bearer ${base64url(link.token)}`;
  let created = false;
  const url = `${origin}/api/s/${link.id}`;
  return {
    ...link,
    url: origin + link.href,
    async put(wire) {
      const headers = created ? { Authorization: bearer } : { "If-None-Match": "*", Authorization: bearer, "X-TTL-Seconds": "3600" };
      const response = await fetch(url, { method: "PUT", headers, body: wire });
      assert.ok(response.ok, `PUT ${response.status}: ${await response.text()}`);
      created = true;
    },
    async revoke() {
      const response = await fetch(url, { method: "DELETE", headers: { Authorization: bearer } });
      assert.ok(response.ok, `DELETE ${response.status}`);
    },
  };
}

async function check(browserType) {
  const browser = await browserType.launch();
  const context = await browser.newContext({ locale: "en-US", timezoneId: "UTC" });
  const page = await context.newPage();
  const problems = [];
  const responses = [];
  await page.addInitScript(() => {
    window.__violations = [];
    document.addEventListener("securitypolicyviolation", (event) => window.__violations.push(`${event.violatedDirective} ${event.blockedURI}`));
  });
  page.on("console", (message) => {
    if (message.type() === "error" && !/Failed to load resource/.test(message.text())) problems.push(message.text());
  });
  page.on("pageerror", (error) => problems.push(String(error)));
  page.on("request", (request) => {
    const { origin: to, pathname } = new URL(request.url());
    if (to !== origin || !/^\/s\/assets\/[a-z.]+$|^\/api\/s\/[A-Za-z0-9_-]{16}$|^\/s\/[A-Za-z0-9_-]{16}$/.test(pathname)) problems.push(`request for ${request.url()}`);
  });
  page.on("response", (response) => responses.push(response));
  const title = () => page.locator("h1").textContent();
  const until = async (what, test) => {
    for (let i = 0; i < 100; i++) {
      if (await test()) return;
      await new Promise((resolve) => setTimeout(resolve, 50));
    }
    assert.fail(`${browserType.name()}: ${what}`);
  };

  // The protocol's vector, as the app would upload it.
  const vector = vectors.seal[0];
  const fixed = share({ id: vector.id, token: Buffer.from(vector.manageTokenBase64URL, "base64url"), href: `/s/${vector.id}#${vector.key}` });
  if (browserType === chromium) await fixed.put(Buffer.from(vector.wireBase64, "base64"));
  const first = await page.goto(`${origin}/s/${vector.id}#${vector.key}`);
  for (const [name, value] of Object.entries(PAGE_HEADERS)) assert.equal(first.headers()[name.toLowerCase()], value, name);
  await until("the vector opens", async () => (await title()) === "Saturday session");
  for (const response of responses) {
    const path = new URL(response.url()).pathname;
    const type = response.headers()["content-type"];
    if (path.endsWith(".mjs")) assert.equal(type, "text/javascript; charset=utf-8");
    if (path.endsWith(".css")) assert.equal(type, "text/css; charset=utf-8");
    if (path.endsWith(".svg")) assert.equal(type, "image/svg+xml");
    if (path.startsWith("/api/")) assert.equal(type, "application/octet-stream");
  }

  // A live session: asked about again with its tag, updated in place, then revoked.
  const live = share();
  const start = Math.floor(Date.now() / 1000) - 7200;
  await live.put(seal({ id: live.id, key: live.key, snapshot: evening({ startEpoch: start, live: true, upTo: 7200 }) }));
  await page.clock.install();
  await page.goto(live.url);
  await until("the live session opens", async () => (await title()) === "Saturday at the lake");
  await until("the Refresh control shows", () => page.getByRole("button", { name: "Refresh" }).isVisible());

  const asked = [];
  page.on("request", (request) => {
    if (request.url().includes("/api/")) asked.push(request.headers()["if-none-match"]);
  });
  // "Up to date" is what the page says to a 304, which the binary gives to the blob's own tag.
  await page.getByRole("button", { name: "Refresh" }).click();
  await until("a check is answered 304", async () => (await page.locator(".refresh-note").textContent()) === "Up to date");
  assert.match(asked[0], /^"[A-Za-z0-9_-]+"$/);

  await live.put(seal({ id: live.id, key: live.key, snapshot: { ...evening({ startEpoch: start, live: true, upTo: 7200 }), title: "Updated through the binary" } }));
  await page.clock.fastForward(60_000);
  await until("the update shows in place", async () => (await title()) === "Updated through the binary");

  await live.revoke();
  await page.clock.fastForward(60_000);
  await until("the revoked link says so", async () => (await title()) === "This link has expired or was deleted.");

  assert.deepEqual(await page.evaluate(() => window.__violations), []);
  assert.deepEqual(problems, []);
  assert.deepEqual(await context.cookies(), []);
  await browser.close();
  console.log(`✔ ${browserType.name()}: the vector, a live update and a revoked link, served by the binary`);
}

try {
  for (let i = 0; ; i++) {
    const up = await fetch(`${origin}/api/s/health`).then((response) => response.ok, () => false);
    if (up) break;
    assert.ok(i < 100 && child.exitCode === null, `the binary did not start:\n${log}`);
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  await check(chromium);
  await check(webkit);
} finally {
  child.kill();
  await rm(data, { recursive: true, force: true });
}
