// What every browser test shares: a server of its own, a way to publish a session and get its
// link, and a watch on the page that records everything the page must never do.
import { test as base, expect } from "@playwright/test";
import { newLink, seal } from "../helpers.mjs";
import { startServer } from "../server.mjs";

export { expect };

export const test = base.extend({
  server: [
    async ({}, use) => {
      const server = await startServer();
      await use(server);
      await server.close();
    },
    { scope: "worker" },
  ],

  /** `publish(snapshot)` seals a session under a fresh id and key and returns its link. */
  publish: async ({ server }, use) => {
    await use((snapshot, link = newLink()) => {
      server.put(link.id, seal({ id: link.id, key: link.key, snapshot }));
      return { ...link, url: server.origin + link.href };
    });
  },

  /**
   * Records, from before the page's first script: CSP violations, script that ran from a
   * session's text (`window.__xss`), dialogs, console errors, every request, and every write
   * to storage. `watch.clean()` asserts that none of it happened.
   */
  watch: async ({ page, context, server }, use) => {
    const seen = { requests: [], errors: [], dialogs: [] };
    await page.addInitScript(() => {
      window.__xss = [];
      window.__violations = [];
      window.__stored = [];
      document.addEventListener("securitypolicyviolation", (event) => {
        window.__violations.push(`${event.violatedDirective} ${event.blockedURI}`);
      });
      for (const name of ["setItem", "removeItem", "clear"]) {
        const original = Storage.prototype[name];
        Storage.prototype[name] = function (...values) {
          window.__stored.push(`${name} ${values[0] ?? ""}`);
          return original.apply(this, values);
        };
      }
      const cookie = Object.getOwnPropertyDescriptor(Document.prototype, "cookie");
      Object.defineProperty(document, "cookie", {
        get: () => cookie.get.call(document),
        set: (value) => {
          window.__stored.push(`cookie ${value}`);
          cookie.set.call(document, value);
        },
      });
    });
    page.on("request", (request) => seen.requests.push(request.url()));
    page.on("console", (message) => {
      if (message.type() === "error") seen.errors.push(message.text());
    });
    page.on("pageerror", (error) => seen.errors.push(String(error)));
    page.on("dialog", (dialog) => {
      seen.dialogs.push(dialog.message());
      dialog.dismiss().catch(() => {});
    });

    seen.clean = async ({ allowFailedFetch = false } = {}) => {
      const state = await page.evaluate(async () => ({
        xss: window.__xss,
        violations: window.__violations,
        stored: window.__stored,
        local: localStorage.length,
        session: sessionStorage.length,
        cookie: document.cookie,
        databases: typeof indexedDB.databases === "function" ? (await indexedDB.databases()).length : 0,
        caches: typeof caches === "undefined" ? 0 : (await caches.keys()).length,
        workers: "serviceWorker" in navigator ? (await navigator.serviceWorker.getRegistrations()).length : 0,
      }));
      expect(state.xss, "script from the session ran").toEqual([]);
      expect(seen.dialogs, "a dialog opened").toEqual([]);
      expect(state.violations, "the CSP reported a violation").toEqual([]);
      expect(state.stored, "the page wrote to storage").toEqual([]);
      expect([state.local, state.session, state.cookie, state.databases, state.caches, state.workers]).toEqual([0, 0, "", 0, 0, 0]);
      expect(await context.cookies(), "a cookie was set").toEqual([]);
      const errors = allowFailedFetch ? seen.errors.filter((text) => !/Failed to load resource|follow a redirection|Fetch API cannot load/.test(text)) : seen.errors;
      expect(errors, "the console logged an error").toEqual([]);
      for (const url of seen.requests) {
        const { origin, pathname, search } = new URL(url);
        expect(origin, `request to ${origin}`).toBe(server.origin);
        expect(/^\/s\/assets\/[a-z.]+$|^\/api\/s\/[A-Za-z0-9_-]{16}$|^\/s\/[A-Za-z0-9_-]*$/.test(pathname), `request for ${pathname}`).toBe(true);
        expect(search, "a request carried a query").toBe("");
      }
      // The key is in the fragment and nowhere else: no request line or header the server saw holds it.
      const fragment = new URL(page.url()).hash.slice(1);
      if (fragment.length >= 43) {
        for (const request of server.requests) {
          expect(JSON.stringify([request.path, request.query, request.headers])).not.toContain(fragment.slice(0, 43));
        }
      }
      expect(await page.title()).toBe(await page.evaluate(() => (document.documentElement.lang === "zh-Hans" ? "共享的 Piru 场次" : "Shared Piru Session")));
    };
    await use(seen);
  },
});

/** The pill that marks a link being kept up to date. */
export const livePill = (page) => page.locator(".meta-item.live", { hasText: /^Live$/ });

/** The requests the server has answered for one id's blob. */
export const apiRequests = (server, id) => server.requests.filter((request) => request.path === `/api/s/${id}`);
