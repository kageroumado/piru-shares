// A stand-in for the piru-shares binary, for tests and for looking at the page: web/static at
// the real routes with the real response headers, and an in-memory /api/s/<id>.
//
//   node web/test/server.mjs          serves on http://127.0.0.1:8137 and prints sample links
//   PORT=9000 node web/test/server.mjs
import { createServer } from "node:http";
import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { extname, join, normalize, sep } from "node:path";
import { base64url, offlineFragment, seal, vectors } from "./helpers.mjs";
import { evening } from "./demo.mjs";

const STATIC = fileURLToPath(new URL("../static/", import.meta.url));

/** The headers the binary sets on every answer, the API's included. */
export const PAGE_HEADERS = Object.freeze({
  "Content-Security-Policy":
    "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; require-trusted-types-for 'script'; trusted-types 'none'",
  "Cross-Origin-Opener-Policy": "same-origin",
  "Cross-Origin-Resource-Policy": "same-origin",
  "Referrer-Policy": "no-referrer",
  "X-Robots-Tag": "noindex, nofollow, noarchive",
  "X-Content-Type-Options": "nosniff",
});

const TYPES = {
  ".html": "text/html; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".mjs": "text/javascript; charset=utf-8",
  ".svg": "image/svg+xml",
};

const API = /^\/api\/s\/([A-Za-z0-9_-]{16})$/;
const PAGE = /^\/s\/([A-Za-z0-9_-]{16})?$/;
const tagOf = (body) => `"${createHash("sha256").update(body).digest("base64url").slice(0, 16)}"`;
const HOUR = 3600;
const DAY = 86400;

/**
 * The binary's headers beside a blob: its tag, the whole UTC hour of the last write, and the
 * UTC midnight an idle share would end at.
 */
function shareHeaders(share) {
  const today = Math.floor(Date.now() / 1000 / DAY) * DAY;
  return { ETag: share.etag, "X-Share-Updated": String(share.updatedHour), "X-Share-Idle-Expires": String(today + 30 * DAY) };
}

/**
 * Starts the server on `port` (0 picks a free one). Returns its `origin`, the `requests` it has
 * answered, and `put`, `fail` and `remove` to change what `/api/s/<id>` gives.
 */
export async function startServer({ port = 0 } = {}) {
  /** id → { status, body, etag, updatedHour } */
  const shares = new Map();
  const requests = [];

  const send = (response, status, headers, body) => {
    response.writeHead(status, { ...PAGE_HEADERS, "Cache-Control": "no-store", ...headers });
    response.end(body);
  };

  // A file is kept by the browser and asked about each time, as the binary serves it; the page
  // itself is never kept.
  const sendFile = async (request, response, relative) => {
    const path = normalize(join(STATIC, relative));
    // Only the part below web/static is checked for dot names: a checkout may sit under one.
    if (!path.startsWith(STATIC) || path.slice(STATIC.length).split(sep).some((part) => part.startsWith("."))) return send(response, 404, {});
    let body;
    try {
      body = await readFile(path);
    } catch {
      return send(response, 404, {});
    }
    const headers = { "Cache-Control": relative === "index.html" ? "no-store" : "no-cache", ETag: tagOf(body) };
    if (request.headers["if-none-match"] === headers.ETag) return send(response, 304, headers);
    send(response, 200, { ...headers, "Content-Type": TYPES[extname(path)] ?? "application/octet-stream" }, body);
  };

  const server = createServer(async (request, response) => {
    const url = new URL(request.url, "http://localhost");
    requests.push({ method: request.method, path: url.pathname, query: url.search, headers: request.headers });
    if (request.method !== "GET" && request.method !== "HEAD") return send(response, 405, {});

    const api = API.exec(url.pathname);
    if (api) {
      const share = shares.get(api[1]);
      if (!share) return send(response, 404, {});
      if (share.status !== 200) return send(response, share.status, share.headers, share.body);
      if (request.headers["if-none-match"] === share.etag) return send(response, 304, shareHeaders(share));
      return send(response, 200, { "Content-Type": "application/octet-stream", ...shareHeaders(share) }, share.body);
    }
    if (url.pathname.startsWith("/api/")) return send(response, 404, {});

    // The page answers at /s/ and at /s/ followed by exactly an id; anything else is not found.
    if (url.pathname.startsWith("/s/assets/")) return sendFile(request, response, url.pathname.slice("/s/".length));
    if (PAGE.test(url.pathname)) return sendFile(request, response, "index.html");
    return send(response, 404, {});
  });

  await new Promise((resolve) => server.listen(port, "127.0.0.1", resolve));
  return {
    origin: `http://127.0.0.1:${server.address().port}`,
    requests,
    /** Publishes a wire blob under an id, as a PUT from the app would. */
    put(id, wire) {
      const body = Buffer.from(wire);
      shares.set(id, { status: 200, body, etag: tagOf(body), updatedHour: Math.floor(Date.now() / 1000 / HOUR) * HOUR });
    },
    /** Makes an id answer with a status, body and headers of the test's choosing. */
    fail(id, status, body = "", headers = {}) {
      shares.set(id, { status, body: Buffer.from(body), headers });
    },
    remove(id) {
      shares.delete(id);
    },
    close: () => new Promise((resolve) => server.close(resolve)),
  };
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const server = await startServer({ port: Number(process.env.PORT ?? 8137) });
  for (const vector of vectors.seal) server.put(vector.id, Buffer.from(vector.wireBase64, "base64"));

  // Fixed ids and keys, so the printed links stay the same from run to run.
  const demos = [
    { name: "evening, in progress", id: "demo-live-000001", snapshot: evening({ startEpoch: Math.floor(Date.now() / 1000) - 7200, live: true, upTo: 7200 }) },
    { name: "evening, finished", id: "demo-done-000001", snapshot: evening() },
  ];
  const key = Buffer.from(Array.from({ length: 32 }, (_, i) => (0x21 + i * 5) & 0xff));
  for (const demo of demos) server.put(demo.id, seal({ id: demo.id, key, snapshot: demo.snapshot }));

  console.log(`Serving web/static on ${server.origin}\n`);
  for (const vector of vectors.seal) console.log(`  ${vector.name.padEnd(22)} ${server.origin}/s/${vector.id}#${vector.key}`);
  for (const demo of demos) console.log(`  ${demo.name.padEnd(22)} ${server.origin}/s/${demo.id}#${base64url(key)}`);
  console.log(`  ${"offline link".padEnd(22)} ${server.origin}/s/#${offlineFragment(evening())}`);
}
