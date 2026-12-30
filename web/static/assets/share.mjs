// Entry point: reads the link, fetches and opens the blob, shows the session, and keeps a live
// one fresh. The key stays in memory: it is never sent, logged, stored or put in the title.

import { MAX_WIRE_BYTES, POLL_WINDOW_SEC, ShareError, openOffline, openWire, parseLink } from "./core.mjs";
import { pickLanguage, translator } from "./strings.mjs";
import { View } from "./view.mjs";

const POLL_EVERY_MS = 60_000;
const NOW_EVERY_MS = 15_000;
const FETCH_TIMEOUT_MS = 20_000;
/** A tab brought to the front again and again asks the server at most this often. */
const FOREGROUND_GAP_MS = 10_000;
/** A link that does not update is asked about again, on coming back to its tab, at most this often. */
const SNAPSHOT_GAP_MS = 60_000;

const t = translator(pickLanguage(navigator.languages));
document.documentElement.lang = t.language;
document.title = t("pageTitle");

const state = {
  link: null,
  model: null,
  etag: null,
  polling: false,
  openedAt: 0,
  lastCheck: 0,
  checking: null,
  pollTimer: null,
  nowTimer: null,
};

const view = new View(t, { refresh: () => check(true), retry: () => start() });
const nowEpoch = () => Date.now() / 1000;

/**
 * Fetches the blob for an id. Returns `{ wire, etag }`, or `null` for 304. The body is read
 * through a ceiling, so a server that answers with more than a share can hold is cut off.
 */
async function fetchWire(id, etag) {
  const abort = new AbortController();
  const timeout = setTimeout(() => abort.abort(), FETCH_TIMEOUT_MS);
  try {
    let response;
    try {
      response = await fetch(`/api/s/${id}`, {
        headers: etag ? { "If-None-Match": etag } : {},
        cache: "no-store",
        credentials: "omit",
        redirect: "error",
        referrerPolicy: "no-referrer",
        signal: abort.signal,
      });
    } catch {
      throw new ShareError("offline");
    }
    if (response.status === 304) return null;
    if (response.status === 404 || response.status === 410) throw new ShareError("notFound");
    if (response.status === 413) throw new ShareError("tooLarge");
    if (!response.ok) throw new ShareError("busy");

    const chunks = [];
    let total = 0;
    try {
      const reader = response.body.getReader();
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        total += value.byteLength;
        if (total > MAX_WIRE_BYTES) {
          await reader.cancel().catch(() => {});
          throw new ShareError("tooLarge");
        }
        chunks.push(value);
      }
    } catch (error) {
      throw error instanceof ShareError ? error : new ShareError("offline");
    }
    const wire = new Uint8Array(total);
    let offset = 0;
    for (const chunk of chunks) {
      wire.set(chunk, offset);
      offset += chunk.byteLength;
    }
    return { wire, etag: response.headers.get("ETag") };
  } finally {
    clearTimeout(timeout);
  }
}

/** Whether the link is still worth asking about: live, updating, and inside its window. */
function shouldPoll(model) {
  if (state.link.kind !== "sealed" || !model.isLive || !model.autoUpdate) return false;
  const from = model.publishedHourEpoch ?? state.openedAt;
  return nowEpoch() <= from + POLL_WINDOW_SEC;
}

function show(model) {
  state.model = model;
  state.polling = shouldPoll(model);
  view.session(model, { offline: state.link.kind === "offline", live: state.polling, nowEpoch: nowEpoch() });

  clearInterval(state.nowTimer);
  state.nowTimer = model.startEpoch === null ? null : setInterval(() => view.now(nowEpoch()), NOW_EVERY_MS);
  clearInterval(state.pollTimer);
  state.pollTimer = state.polling ? setInterval(() => check(false), POLL_EVERY_MS) : null;
}

function stop() {
  clearInterval(state.nowTimer);
  clearInterval(state.pollTimer);
  state.nowTimer = null;
  state.pollTimer = null;
  state.polling = false;
  state.model = null;
}

async function start() {
  stop();
  state.etag = null;
  state.openedAt = nowEpoch();
  view.opening();
  try {
    state.link = parseLink(location.pathname, location.hash);
    if (state.link.kind === "offline") {
      show(await openOffline(state.link.deflated));
      return;
    }
    const fetched = await fetchWire(state.link.id, null);
    if (fetched === null) throw new ShareError("unreadable");
    const model = await openWire(fetched.wire, state.link.id, state.link.key);
    state.etag = fetched.etag;
    state.lastCheck = Date.now();
    show(model);
  } catch (error) {
    stop();
    view.problem(error instanceof ShareError ? error.code : "unreadable");
  }
}

/** Asks the server whether a live link changed, on the minute or on Refresh. */
function check(manual) {
  if (!state.polling || state.model === null) return Promise.resolve();
  if (!manual && (document.visibilityState !== "visible" || !shouldPoll(state.model))) {
    if (!shouldPoll(state.model)) show(state.model);
    return Promise.resolve();
  }
  return ask(manual);
}

/**
 * Asks again about the link on screen when the reader comes back to it, so a link deleted in
 * the meantime shows as gone: a live one as it polls, any other at most once a minute, and
 * either at once when Back restores the tab from the back-forward cache.
 */
function revisit({ restored }) {
  if (state.model === null || state.link?.kind !== "sealed") return;
  if (state.polling) {
    if (restored || Date.now() - state.lastCheck >= FOREGROUND_GAP_MS) check(false);
  } else if (restored || Date.now() - state.lastCheck >= SNAPSHOT_GAP_MS) {
    ask(false);
  }
}

/**
 * Fetches the blob again under its entity tag. A 304 costs nothing; a new blob is opened and
 * shown in place; a deleted link takes the session off the screen.
 */
function ask(manual) {
  state.checking ??= (async () => {
    state.lastCheck = Date.now();
    const link = state.link;
    try {
      const fetched = await fetchWire(link.id, state.etag);
      if (state.link !== link || state.model === null) return;
      if (fetched === null) {
        if (manual) view.refreshStatus("upToDate");
        return;
      }
      const model = await openWire(fetched.wire, link.id, link.key);
      if (state.link !== link) return;
      state.etag = fetched.etag;
      show(model);
      if (manual) view.refreshStatus("updated");
    } catch (error) {
      if (state.link !== link) return;
      if (error instanceof ShareError && error.code === "notFound") {
        stop();
        view.problem("notFound");
      } else if (manual) {
        view.refreshStatus("failed");
      }
    } finally {
      state.checking = null;
    }
  })();
  return state.checking;
}

document.addEventListener("visibilitychange", () => {
  if (document.visibilityState !== "visible") return;
  if (state.model !== null) view.now(nowEpoch());
  revisit({ restored: false });
});

addEventListener("pageshow", (event) => {
  if (!event.persisted) return;
  if (state.model !== null) view.now(nowEpoch());
  revisit({ restored: true });
});

// A key pasted into the address bar after the page loaded opens the link as a fresh visit.
addEventListener("hashchange", () => start());

start();
