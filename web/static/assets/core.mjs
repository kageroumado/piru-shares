// Everything about a share link that needs no DOM: parsing the link, opening the sealed blob,
// bounded inflate, turning untrusted JSON into the model the page draws, reading curves, and
// the two text exports. Runs unchanged in a browser and in Node.

export const AAD_PREFIX = "piru-public-share/1|";
export const WIRE_LENGTHS = Object.freeze([4125, 16413, 65565]);
export const MAX_WIRE_BYTES = 65565;
export const MAX_DEFLATED_BYTES = 65532;
export const INFLATE_LIMIT_BYTES = 2 * 1024 * 1024;

/** How long after `publishedHourEpoch` a live link is still polled. */
export const POLL_WINDOW_SEC = 19 * 3600;

export const CAPS = Object.freeze({
  doses: 200,
  lanes: 100,
  eliminations: 100,
  classWarnings: 200,
  pkFindings: 200,
  notes: 500,
  descriptors: 40,
  samples: 256,
  /** Prose: a summary, a note, an interaction's detail. */
  text: 4000,
  /** One-line labels: a name, a unit, a route, a title. */
  label: 200,
  url: 2000,
});

/** The largest time offset the page accepts, a year of seconds. */
export const MAX_OFFSET_SEC = 366 * 86400;
const MIN_EPOCH = 946684800; // 2000-01-01
const MAX_EPOCH = 7258118400; // 2200-01-01

/**
 * Why a link did not open. `code` is one of: incomplete, notFound, unreadable, newer, tooLarge,
 * offline, busy, unsupported. The message never carries data from the link.
 */
export class ShareError extends Error {
  constructor(code, detail) {
    super(code);
    this.name = "ShareError";
    this.code = code;
    this.detail = detail;
  }
}

// MARK: - Link

const ID_PATTERN = /^[A-Za-z0-9_-]{16}$/;
const BASE64URL = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";
const BASE64URL_VALUES = new Int8Array(128).fill(-1);
for (let i = 0; i < BASE64URL.length; i++) BASE64URL_VALUES[BASE64URL.charCodeAt(i)] = i;

/** Unpadded base64url to bytes, or `null` when the text holds any other character. */
export function base64urlDecode(text) {
  if (typeof text !== "string" || text.length % 4 === 1) return null;
  const out = new Uint8Array(Math.floor((text.length * 3) / 4));
  let acc = 0;
  let bits = 0;
  let o = 0;
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    const value = code < 128 ? BASE64URL_VALUES[code] : -1;
    if (value < 0) return null;
    acc = ((acc << 6) | value) & 0xffff;
    bits += 6;
    if (bits >= 8) {
      bits -= 8;
      out[o++] = (acc >> bits) & 0xff;
    }
  }
  return out;
}

/**
 * Reads `location.pathname` and `location.hash`.
 * `/s/<id>#<key>` gives `{ kind: "sealed", id, key }`; `/s/#v1:<data>` gives
 * `{ kind: "offline", deflated }`. Anything else throws a `ShareError`.
 */
export function parseLink(pathname, hash) {
  const fragment = typeof hash === "string" ? hash.replace(/^#/, "") : "";
  const match = /^\/s(?:\/([^/]*))?\/?$/.exec(typeof pathname === "string" ? pathname : "");
  const segment = match?.[1] ?? "";

  if (segment === "") {
    const version = /^v(\d+):/.exec(fragment);
    if (!version) throw new ShareError("incomplete");
    if (version[1] !== "1") throw new ShareError("newer");
    const body = fragment.slice(version[0].length);
    if (body.length > Math.ceil((MAX_DEFLATED_BYTES * 4) / 3)) throw new ShareError("tooLarge");
    const deflated = base64urlDecode(body);
    if (!deflated || deflated.length === 0) throw new ShareError("incomplete");
    return { kind: "offline", deflated };
  }

  if (!ID_PATTERN.test(segment)) throw new ShareError("incomplete");
  // A link pasted at the end of a sentence can arrive with the sentence's punctuation.
  const key = base64urlDecode(fragment.replace(/[.,;:!?)\]}>'"]+$/, ""));
  if (!key || key.length !== 32) throw new ShareError("incomplete");
  return { kind: "sealed", id: segment, key };
}

// MARK: - Opening

/**
 * Inflates raw DEFLATE data, giving up the moment the output passes `limit` bytes: the stream
 * is cancelled, so a small blob that expands to gigabytes is never held in memory.
 */
export async function inflateRaw(deflated, limit = INFLATE_LIMIT_BYTES) {
  if (typeof DecompressionStream !== "function") throw new ShareError("unsupported");
  let stream;
  try {
    stream = new DecompressionStream("deflate-raw");
  } catch {
    throw new ShareError("unsupported");
  }
  const writer = stream.writable.getWriter();
  // The write settles only as the reader drains, so it is left running beside the read loop.
  const written = writer
    .write(deflated)
    .then(() => writer.close())
    .catch(() => {});
  const reader = stream.readable.getReader();
  const chunks = [];
  let total = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      total += value.byteLength;
      if (total > limit) throw new ShareError("tooLarge", { read: total });
      chunks.push(value);
    }
  } catch (error) {
    await reader.cancel().catch(() => {});
    await writer.abort().catch(() => {});
    await written;
    if (error instanceof ShareError) throw error;
    throw new ShareError("unreadable");
  }
  await written;
  const out = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    out.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return out;
}

/** Inflated bytes to the model: strict UTF-8, JSON, then `normalizeSnapshot`. */
export function decodeSnapshot(bytes) {
  let json;
  try {
    json = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(bytes));
  } catch {
    throw new ShareError("unreadable");
  }
  return normalizeSnapshot(json);
}

/**
 * Opens a wire blob fetched for `id` with the link's 32-byte key.
 * wire = 0x01 ‖ nonce(12) ‖ AES-256-GCM(frame) ‖ tag(16), frame = uint32_be(n) ‖ deflate(n) ‖ zeros.
 */
export async function openWire(wire, id, key) {
  const subtle = globalThis.crypto?.subtle;
  if (!subtle) throw new ShareError("unsupported");
  if (!(wire instanceof Uint8Array) || wire.length === 0) throw new ShareError("unreadable");
  if (wire.length > MAX_WIRE_BYTES) throw new ShareError("tooLarge");
  if (wire[0] !== 0x01) {
    // The first byte is the format's version. A small number above 1 is a later format;
    // anything else is not a share at all.
    throw new ShareError(wire[0] > 0x01 && wire[0] < 0x10 ? "newer" : "unreadable");
  }
  if (!WIRE_LENGTHS.includes(wire.length)) throw new ShareError("unreadable");
  if (!ID_PATTERN.test(id) || !(key instanceof Uint8Array) || key.length !== 32) {
    throw new ShareError("incomplete");
  }

  let frame;
  try {
    const cryptoKey = await subtle.importKey("raw", key, "AES-GCM", false, ["decrypt"]);
    const plain = await subtle.decrypt(
      { name: "AES-GCM", iv: wire.subarray(1, 13), additionalData: new TextEncoder().encode(AAD_PREFIX + id), tagLength: 128 },
      cryptoKey,
      wire.subarray(13),
    );
    frame = new Uint8Array(plain);
  } catch {
    throw new ShareError("unreadable");
  }

  if (frame.length < 4) throw new ShareError("unreadable");
  const deflatedLength = new DataView(frame.buffer, frame.byteOffset, frame.byteLength).getUint32(0, false);
  if (deflatedLength === 0 || 4 + deflatedLength > frame.length) throw new ShareError("unreadable");
  return decodeSnapshot(await inflateRaw(frame.subarray(4, 4 + deflatedLength)));
}

/** Opens the data of an offline link (`#v1:`), through the same inflate ceiling and normalizer. */
export async function openOffline(deflated) {
  if (!(deflated instanceof Uint8Array) || deflated.length === 0) throw new ShareError("incomplete");
  if (deflated.length > MAX_DEFLATED_BYTES) throw new ShareError("tooLarge");
  return decodeSnapshot(await inflateRaw(deflated));
}

// MARK: - Normalizing

const isRecord = (value) => value !== null && typeof value === "object" && !Array.isArray(value);
const field = (record, key) => (Object.hasOwn(record, key) ? record[key] : undefined);
const isFiniteNumber = (value) => typeof value === "number" && Number.isFinite(value);

// C0 and C1 controls other than tab and line feed, and the two Unicode line separators.
const CONTROLS = /[\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F-\u009F\u2028\u2029]/g;

function cut(value, max) {
  if (value.length <= max) return value;
  // Never leave half of a surrogate pair at the end.
  const code = value.charCodeAt(max - 1);
  return value.slice(0, code >= 0xd800 && code <= 0xdbff ? max - 1 : max);
}

/** Prose: cut to the cap, control characters removed, line breaks kept. `null` when empty. */
function prose(value, max = CAPS.text) {
  if (typeof value !== "string") return null;
  const text = cut(value, max).replace(/\r\n?/g, "\n").replace(CONTROLS, "").trim();
  return text === "" ? null : text;
}

/** A one-line label: as `prose`, with every run of whitespace made one space. */
function label(value, max = CAPS.label) {
  if (typeof value !== "string") return null;
  const text = cut(value, max).replace(CONTROLS, "").replace(/\s+/g, " ").trim();
  return text === "" ? null : text;
}

/** A time offset in whole seconds, 0…`MAX_OFFSET_SEC`. `null` when it is not a finite number. */
function offset(value) {
  if (!isFiniteNumber(value)) return null;
  return Math.min(Math.max(Math.round(value), 0), MAX_OFFSET_SEC);
}

function duration(value) {
  const seconds = offset(value);
  return seconds === null || seconds < 1 ? null : seconds;
}

function integerIn(value, min, max) {
  return isFiniteNumber(value) && Number.isInteger(value) && value >= min && value <= max ? value : null;
}

function epoch(value) {
  return isFiniteNumber(value) && value >= MIN_EPOCH && value <= MAX_EPOCH ? Math.floor(value) : null;
}

/** Three Display P3 components clamped to 0…1, or `null`. */
function color(value) {
  if (!Array.isArray(value) || value.length !== 3) return null;
  const out = [];
  for (let i = 0; i < 3; i++) {
    if (!isFiniteNumber(value[i])) return null;
    out.push(Math.min(Math.max(value[i], 0), 1));
  }
  return out;
}

/**
 * 2…256 samples, each rounded and clamped to 0…255. A list that is longer, shorter or holds
 * anything but finite numbers is no curve: cutting it would move every sample in time.
 */
function samples(value) {
  if (!Array.isArray(value) || value.length < 2 || value.length > CAPS.samples) return null;
  const out = new Array(value.length);
  for (let i = 0; i < value.length; i++) {
    if (!isFiniteNumber(value[i])) return null;
    out[i] = Math.min(Math.max(Math.round(value[i]), 0), 255);
  }
  return out;
}

function list(value, cap, normalize) {
  if (!Array.isArray(value)) return [];
  const out = [];
  const end = Math.min(value.length, cap);
  for (let i = 0; i < end; i++) {
    const item = isRecord(value[i]) ? normalize(value[i]) : null;
    if (item) out.push(item);
  }
  return out;
}

const PHASE_KEYS = ["onsetEnd", "comeupEnd", "peakEnd", "offsetEnd", "afterEnd"];

/** Phase boundaries in seconds from the dose, forced into order. `null` unless all five are numbers. */
function phases(value) {
  if (!isRecord(value)) return null;
  const out = {};
  let previous = 0;
  for (const key of PHASE_KEYS) {
    const seconds = offset(field(value, key));
    if (seconds === null) return null;
    previous = Math.max(previous, seconds);
    out[key] = previous;
  }
  return out;
}

function curve(value) {
  if (!isRecord(value)) return null;
  const durSec = duration(field(value, "durSec"));
  const points = samples(field(value, "samples"));
  if (durSec === null || points === null) return null;
  return { durSec, shapeOnly: field(value, "shapeOnly") === true, samples: points };
}

function formatAmount(amount) {
  return amount.toLocaleString("en-US", { maximumSignificantDigits: 4, useGrouping: false });
}

function dose(value) {
  const name = label(field(value, "name"));
  const tSec = offset(field(value, "tSec"));
  if (name === null || tSec === null) return null;
  const rawAmount = field(value, "amount");
  const amount = isFiniteNumber(rawAmount) && rawAmount >= 0 && rawAmount <= 1e12 ? rawAmount : null;
  const unit = label(field(value, "unit"), 40);
  const endSec = offset(field(value, "endSec"));
  return {
    name,
    amountText:
      label(field(value, "amountText")) ??
      (amount === null ? null : unit === null ? formatAmount(amount) : `${formatAmount(amount)} ${unit}`),
    unknown: field(value, "unknown") === true,
    routeText: label(field(value, "routeText")) ?? label(field(value, "route")),
    tSec,
    endSec: endSec !== null && endSec > tSec ? endSec : null,
    color: color(field(value, "color")),
    background: field(value, "background") === true,
    endsInSleep: field(value, "endsInSleep") === true,
    phases: phases(field(value, "phases")),
    curve: curve(field(value, "curve")),
  };
}

function lane(value) {
  const name = label(field(value, "name"));
  const startSec = offset(field(value, "startSec"));
  const durSec = duration(field(value, "durSec"));
  const points = samples(field(value, "samples"));
  if (name === null || startSec === null || durSec === null || points === null) return null;
  return {
    name,
    color: color(field(value, "color")),
    doseCount: integerIn(field(value, "doseCount"), 1, 9999) ?? 1,
    startSec,
    durSec,
    samples: points,
  };
}

const ELIMINATION_MODELS = ["firstOrder", "zeroOrder"];

function elimination(value) {
  const name = label(field(value, "name"));
  if (name === null) return null;
  const model = ELIMINATION_MODELS.includes(field(value, "model")) ? field(value, "model") : "unknown";
  const startSec = offset(field(value, "startSec"));
  const durSec = duration(field(value, "durSec"));
  const points = samples(field(value, "samples"));
  const rawPeak = field(value, "peakAmount");
  const peakAmount = isFiniteNumber(rawPeak) && rawPeak > 0 && rawPeak <= 1e12 ? rawPeak : null;
  const rawHalfLife = field(value, "halfLifeMin");
  const modeled = model !== "unknown" && startSec !== null && durSec !== null && points !== null && peakAmount !== null;
  return {
    name,
    color: color(field(value, "color")),
    doseCount: integerIn(field(value, "doseCount"), 1, 9999) ?? 1,
    model,
    halfLifeMin: model === "firstOrder" && isFiniteNumber(rawHalfLife) && rawHalfLife > 0 && rawHalfLife <= 1e7 ? rawHalfLife : null,
    unit: label(field(value, "unit"), 40),
    startSec: modeled ? startSec : null,
    durSec: modeled ? durSec : null,
    peakAmount: modeled ? peakAmount : null,
    samples: modeled ? points : null,
    t50Sec: model === "unknown" ? null : offset(field(value, "t50Sec")),
    t90Sec: model === "unknown" ? null : offset(field(value, "t90Sec")),
    clearedSec: model === "unknown" ? null : offset(field(value, "clearedSec")),
  };
}

const SEVERITIES = ["caution", "unsafe", "dangerous"];

function classWarning(value) {
  const a = label(field(value, "a"));
  const b = label(field(value, "b"));
  const detail = prose(field(value, "detail"));
  if ((a === null || b === null) && detail === null) return null;
  return { severity: SEVERITIES.includes(field(value, "severity")) ? field(value, "severity") : null, a, b, detail };
}

/** The URL's normalized form when it is plain `https:` with a host and no credentials, else `null`. */
export function httpsURL(value) {
  if (typeof value !== "string" || value.length > CAPS.url) return null;
  let url;
  try {
    url = new URL(value);
  } catch {
    return null;
  }
  if (url.protocol !== "https:" || url.hostname === "" || url.username !== "" || url.password !== "") return null;
  return url.href;
}

function pkFinding(value) {
  const subject = label(field(value, "subject"));
  const counterpart = label(field(value, "with"));
  const mechanism = prose(field(value, "mechanism"));
  const effect = prose(field(value, "effect"));
  if (subject === null && counterpart === null && effect === null) return null;
  let source = null;
  const rawSource = field(value, "source");
  if (isRecord(rawSource)) {
    const url = httpsURL(field(rawSource, "url"));
    const text = label(field(rawSource, "label")) ?? (url === null ? null : new URL(url).hostname);
    if (text !== null) source = { label: text, url };
  }
  return { subject, with: counterpart, mechanism, effect, source };
}

const NOTE_KINDS = ["observation", "checkIn", "summary"];

function note(value) {
  const tSec = offset(field(value, "tSec"));
  if (tSec === null) return null;
  const rawHeartRate = field(value, "heartRate");
  const out = {
    tSec,
    kind: NOTE_KINDS.includes(field(value, "kind")) ? field(value, "kind") : "observation",
    text: prose(field(value, "text")),
    shulgin: integerIn(field(value, "shulgin"), 0, 4),
    mood: integerIn(field(value, "mood"), -3, 3),
    energy: integerIn(field(value, "energy"), -3, 3),
    social: integerIn(field(value, "social"), -3, 3),
    worked: integerIn(field(value, "worked"), -1, 1),
    descriptors: list(field(value, "descriptors"), CAPS.descriptors, (item) => {
      const name = label(field(item, "name"));
      return name === null ? null : { name, domain: label(field(item, "domain")) };
    }),
    heartRate: isFiniteNumber(rawHeartRate) && rawHeartRate >= 20 && rawHeartRate <= 300 ? Math.round(rawHeartRate) : null,
  };
  const empty =
    out.text === null && out.shulgin === null && out.mood === null && out.energy === null &&
    out.social === null && out.worked === null && out.heartRate === null && out.descriptors.length === 0;
  return empty ? null : out;
}

const LANGUAGE_TAG = /^[A-Za-z]{2,3}(?:-[A-Za-z0-9]{2,8}){0,3}$/;

/**
 * Turns parsed JSON of any shape into the model the page draws. Every field is type-checked,
 * every list capped, every number clamped, and nothing is copied that is not named here.
 * Throws `ShareError("newer")` for a later `v` and `ShareError("unreadable")` for anything that
 * is not a version 1 session.
 */
export function normalizeSnapshot(json) {
  try {
    return normalize(json);
  } catch (error) {
    if (error instanceof ShareError) throw error;
    throw new ShareError("unreadable");
  }
}

function normalize(json) {
  if (!isRecord(json)) throw new ShareError("unreadable");
  const version = field(json, "v");
  if (isFiniteNumber(version) && version > 1) throw new ShareError("newer");
  if (version !== 1 || field(json, "kind") !== "piru-public-session") throw new ShareError("unreadable");

  const startEpoch = epoch(field(json, "startEpoch"));
  const clock = field(json, "timeMode") === "clock" && startEpoch !== null;
  const language = field(json, "lang");

  const doses = list(field(json, "doses"), CAPS.doses, dose);
  const lanes = list(field(json, "lanes"), CAPS.lanes, lane);
  const notes = list(field(json, "notes"), CAPS.notes, note);

  // What the timeline draws: the app's stacked lanes, and each modeled dose whose substance
  // has no lane as a curve of its own. Curves are never added together here.
  const laneNames = new Set(lanes.map((item) => item.name));
  const series = lanes.slice();
  for (const item of doses) {
    if (series.length >= CAPS.lanes) break;
    if (item.curve === null || laneNames.has(item.name)) continue;
    series.push({ name: item.name, color: item.color, doseCount: 1, startSec: item.tSec, durSec: item.curve.durSec, samples: item.curve.samples });
  }
  for (const item of series) item.tangents = tangents(item.samples);

  const eliminations = list(field(json, "eliminations"), CAPS.eliminations, elimination);
  for (const item of eliminations) item.tangents = item.samples === null ? null : tangents(item.samples);

  let spanSec = 0;
  for (const item of series) spanSec = Math.max(spanSec, item.startSec + item.durSec);
  for (const item of doses) spanSec = Math.max(spanSec, item.endSec ?? item.tSec);
  for (const item of notes) spanSec = Math.max(spanSec, item.tSec);

  return {
    lang: typeof language === "string" && LANGUAGE_TAG.test(language) ? language : null,
    timeMode: clock ? "clock" : "relative",
    startEpoch: clock ? startEpoch : null,
    publishedHourEpoch: epoch(field(json, "publishedHourEpoch")),
    isLive: field(json, "isLive") === true,
    autoUpdate: field(json, "autoUpdate") === true,
    title: label(field(json, "title")),
    summary: prose(field(json, "summary")),
    doses,
    series,
    eliminations,
    classWarnings: list(field(json, "classWarnings"), CAPS.classWarnings, classWarning),
    pkFindings: list(field(json, "pkFindings"), CAPS.pkFindings, pkFinding),
    notes,
    spanSec: Math.min(Math.max(spanSec, 60), MAX_OFFSET_SEC),
  };
}

// MARK: - Reading curves

/**
 * Tangents of the monotone cubic through evenly spaced samples (Fritsch–Carlson), so the drawn
 * curve passes through every sample and never rises above or dips below its neighbors.
 */
export function tangents(points) {
  const n = points.length;
  const out = new Float64Array(n);
  if (n < 2) return out;
  const delta = new Float64Array(n - 1);
  for (let i = 0; i < n - 1; i++) delta[i] = points[i + 1] - points[i];
  out[0] = delta[0];
  out[n - 1] = delta[n - 2];
  for (let i = 1; i < n - 1; i++) out[i] = delta[i - 1] * delta[i] <= 0 ? 0 : (delta[i - 1] + delta[i]) / 2;
  for (let i = 0; i < n - 1; i++) {
    if (delta[i] === 0) {
      out[i] = 0;
      out[i + 1] = 0;
      continue;
    }
    const a = out[i] / delta[i];
    const b = out[i + 1] / delta[i];
    const sum = a * a + b * b;
    if (sum > 9) {
      const scale = 3 / Math.sqrt(sum);
      out[i] = scale * a * delta[i];
      out[i + 1] = scale * b * delta[i];
    }
  }
  return out;
}

/**
 * The value (0…255) of a sampled curve at `tSec`, or `null` outside `[startSec, startSec + durSec]`.
 * `item` is anything with `startSec`, `durSec`, `samples` and `tangents`.
 */
export function valueAt(item, tSec) {
  if (!item.samples || tSec < item.startSec || tSec > item.startSec + item.durSec) return null;
  const last = item.samples.length - 1;
  const position = ((tSec - item.startSec) / item.durSec) * last;
  const i = Math.min(Math.floor(position), last - 1);
  const u = position - i;
  const y0 = item.samples[i];
  const y1 = item.samples[i + 1];
  const m0 = item.tangents ? item.tangents[i] : y1 - y0;
  const m1 = item.tangents ? item.tangents[i + 1] : y1 - y0;
  const u2 = u * u;
  const u3 = u2 * u;
  const value = (2 * u3 - 3 * u2 + 1) * y0 + (u3 - 2 * u2 + u) * m0 + (-2 * u3 + 3 * u2) * y1 + (u3 - u2) * m1;
  return Math.min(Math.max(value, 0), 255);
}

/** The phase a dose is in at `tSec`: before, onset, comeup, peak, offset, afterglow, ended. `null` without phases. */
export function phaseAt(item, tSec) {
  if (item.phases === null) return null;
  const elapsed = tSec - item.tSec;
  if (elapsed < 0) return "before";
  if (elapsed <= item.phases.onsetEnd) return "onset";
  if (elapsed <= item.phases.comeupEnd) return "comeup";
  if (elapsed <= item.phases.peakEnd) return "peak";
  if (elapsed <= item.phases.offsetEnd) return "offset";
  if (elapsed <= item.phases.afterEnd) return "afterglow";
  return "ended";
}

// With several doses of one substance under way, the phase named is the one furthest toward
// the top of the curve: a redose at its peak outranks an earlier dose already wearing off.
const PHASE_RANK = ["afterglow", "onset", "offset", "comeup", "peak"];

/**
 * One substance at one moment: `intensity` 0…1 of the graph's axis (or `null` outside its
 * curves), `phase` (`ended` once every dose is over, `before` when none has begun), `sleep`
 * for the ended glyph, and the modeled `amount` in the body.
 */
export function substanceAt(model, name, tSec) {
  let intensity = null;
  for (const item of model.series) {
    if (item.name !== name) continue;
    const value = valueAt(item, tSec);
    if (value !== null) intensity = Math.max(intensity ?? 0, value / 255);
  }

  let phase = null;
  let sleep = false;
  let rank = -1;
  let lastEnded = null;
  let anyBefore = false;
  for (const item of model.doses) {
    if (item.name !== name) continue;
    const current = phaseAt(item, tSec);
    if (current === null) continue;
    if (current === "before") anyBefore = true;
    else if (current === "ended") {
      if (lastEnded === null || item.tSec >= lastEnded.tSec) lastEnded = item;
    } else if (PHASE_RANK.indexOf(current) > rank) {
      rank = PHASE_RANK.indexOf(current);
      phase = current;
    }
  }
  if (phase === null) {
    if (lastEnded !== null) {
      phase = "ended";
      sleep = lastEnded.endsInSleep;
    } else if (anyBefore) phase = "before";
  }

  let amount = null;
  for (const item of model.eliminations) {
    if (item.name !== name || item.samples === null) continue;
    const value = valueAt(item, tSec);
    if (value !== null) amount = { value: (value / 255) * item.peakAmount, unit: item.unit };
    break;
  }
  return { intensity, phase, sleep, amount };
}

/** Names the timeline has something to say about, in drawing order, each once. */
export function substanceNames(model) {
  const names = [];
  const seen = new Set();
  const add = (name) => {
    if (!seen.has(name)) {
      seen.add(name);
      names.push(name);
    }
  };
  for (const item of model.series) add(item.name);
  for (const item of model.eliminations) if (item.samples !== null) add(item.name);
  return names;
}

/** The moment the tallest curve is highest: where the scrubber starts on a finished session. */
export function peakMoment(model) {
  let best = -1;
  let moment = 0;
  for (const item of model.series) {
    for (let i = 0; i < item.samples.length; i++) {
      if (item.samples[i] > best) {
        best = item.samples[i];
        moment = item.startSec + (i / (item.samples.length - 1)) * item.durSec;
      }
    }
  }
  return Math.round(Math.min(moment, model.spanSec));
}

// MARK: - Color

const srgbEncode = (linear) => (linear <= 0.0031308 ? 12.92 * linear : 1.055 * linear ** (1 / 2.4) - 0.055);
const srgbDecode = (encoded) => (encoded <= 0.04045 ? encoded / 12.92 : ((encoded + 0.055) / 1.055) ** 2.4);

/** Display P3 components (0…1) as sRGB bytes, clipped at the sRGB gamut. */
export function p3ToSRGB([r, g, b]) {
  const lr = srgbDecode(r);
  const lg = srgbDecode(g);
  const lb = srgbDecode(b);
  const linear = [
    1.2249401763 * lr - 0.2249401763 * lg,
    -0.0420569547 * lr + 1.0420569547 * lg,
    -0.0196375546 * lr - 0.0786360456 * lg + 1.0982736002 * lb,
  ];
  return linear.map((value) => Math.round(srgbEncode(Math.min(Math.max(value, 0), 1)) * 255));
}

/** The two CSS color values for a normalized color: an sRGB one every browser reads, and Display P3. */
export function cssColors(components) {
  const [r, g, b] = p3ToSRGB(components);
  const p3 = components.map((value) => value.toFixed(4)).join(" ");
  return { srgb: `rgb(${r} ${g} ${b})`, p3: `color(display-p3 ${p3})` };
}

// MARK: - Words for times and amounts

/** `T+1:20`: hours and zero-padded minutes from the first dose. */
export function tPlus(seconds) {
  const minutes = Math.round(Math.max(seconds, 0) / 60);
  return `T+${Math.floor(minutes / 60)}:${String(minutes % 60).padStart(2, "0")}`;
}

/** `2h 30m`, `45m`, `3d 4h`. */
export function durationText(seconds) {
  const minutes = Math.round(Math.max(seconds, 0) / 60);
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  if (hours < 48) return minutes % 60 === 0 ? `${hours}h` : `${hours}h ${minutes % 60}m`;
  const days = Math.floor(hours / 24);
  return hours % 24 === 0 ? `${days}d` : `${days}d ${hours % 24}h`;
}

/** An amount with at most three significant digits below 100 and none after the point above. */
export function amountText(value, unit) {
  const rounded = value >= 100 ? Math.round(value) : Number(value.toPrecision(value >= 10 ? 3 : 2));
  const number = rounded.toLocaleString("en-US", { maximumFractionDigits: 3, useGrouping: false });
  return unit === null ? number : `${number} ${unit}`;
}

export const SHULGIN_GLYPHS = Object.freeze(["±", "+", "++", "+++", "++++"]);

/** `+2`, `−1`, `0`. */
export function signed(value) {
  return value > 0 ? `+${value}` : value < 0 ? `−${Math.abs(value)}` : "0";
}

/** Doses and notes in time order; at the same moment a dose comes first. */
export function entries(model) {
  const out = [
    ...model.doses.map((item, index) => ({ kind: "dose", tSec: item.tSec, order: index, dose: item })),
    ...model.notes.map((item, index) => ({ kind: "note", tSec: item.tSec, order: model.doses.length + index, note: item })),
  ];
  return out.sort((a, b) => a.tSec - b.tSec || a.order - b.order);
}

/** Every descriptor of the session by domain (in order of first appearance), with the moment it was first noted. */
export function descriptorsByDomain(model) {
  const domains = new Map();
  const seen = new Set();
  for (const item of model.notes.slice().sort((a, b) => a.tSec - b.tSec)) {
    for (const descriptor of item.descriptors) {
      const domain = descriptor.domain ?? "";
      const key = `${domain}\u0000${descriptor.name}`;
      if (seen.has(key)) continue;
      seen.add(key);
      if (!domains.has(domain)) domains.set(domain, []);
      domains.get(domain).push({ name: descriptor.name, tSec: item.tSec });
    }
  }
  return [...domains].map(([domain, rows]) => ({ domain, rows }));
}

/** A note's descriptors grouped by domain, in the order they were chosen. */
export function groupDescriptors(descriptors) {
  const domains = new Map();
  for (const descriptor of descriptors) {
    const domain = descriptor.domain ?? "";
    if (!domains.has(domain)) domains.set(domain, []);
    domains.get(domain).push(descriptor.name);
  }
  return [...domains].map(([domain, names]) => ({ domain, names }));
}

// MARK: - Text exports

// Both documents are English whatever language the page is in, as the app's own exports are:
// they are the portable form, read by people and by tools.

const WORKED_WORDS = { "-1": "less than usual", 0: "about right", 1: "more than usual" };
const SEVERITY_WORDS = { caution: "Caution", unsafe: "Unsafe", dangerous: "Dangerous" };
const PHASE_COLUMNS = [
  ["kicks in", "onsetEnd"],
  ["peak begins", "comeupEnd"],
  ["starts wearing off", "peakEnd"],
  ["effects end", "afterEnd"],
];

// The copied documents are pasted where Markdown is rendered, and the session's text was
// written by whoever made the link. Every string from a session goes through `inline`, `block`
// or `cell`, so that a renderer shows its characters and makes nothing of them: no image, no
// link, no HTML, no heading.

const MARKDOWN_MARKS = /[\\`*_[\]|<>~]|!(?=\[)|&(?=#?[A-Za-z0-9]+;)/g;
const ENTITIES = { "<": "&lt;", ">": "&gt;", "&": "&amp;" };
const LINE_BREAK = /\r\n?|\n/;

/**
 * One line of session text as Markdown that renders as those characters. Marks that open
 * emphasis, code, a link, an image or a table cell get a backslash; `<` and `>` become
 * entities, and so does an `&` that would begin one. What can open nothing stays as written:
 * a `!` before anything but `[`, an `&` between words, and the `~` of "~30 min", which starts
 * a word before a digit and so can close no strikethrough. Line breaks become spaces.
 */
function inline(text) {
  const line = (text ?? "").split(LINE_BREAK).map((part) => part.trim()).filter((part) => part !== "").join(" ");
  return line.replace(MARKDOWN_MARKS, (mark, at) => {
    const approximately = mark === "~" && /\d/.test(line.charAt(at + 1)) && (at === 0 || /\s/.test(line.charAt(at - 1)));
    return approximately ? mark : (ENTITIES[mark] ?? `\\${mark}`);
  });
}

/**
 * An escaped line that starts a block, with the marker a renderer would read there taken
 * away: a heading's `#`, a list's `-`, `+`, `1.` or `1)`, a definition's `:`, and a row of
 * `=` or `-` that would make a heading of the line above. `>`, `*`, `_`, a code fence and a
 * table's `|` are already escaped; indentation that would make a code block is trimmed.
 */
function blockStart(line) {
  return line
    .replace(/^(?=#|[-+:](?:\s|$)|[-=]+\s*$)/, "\\")
    .replace(/^(\d+)([.)])(?=\s|$)/, "$1\\$2");
}

/** Session text of any number of lines as Markdown paragraphs, each line after the first behind `indent`. */
function block(text, indent = "") {
  const lines = (text ?? "").split(LINE_BREAK).map((line) => blockStart(inline(line)));
  // One empty line between paragraphs, none at either end.
  return lines
    .filter((line, index) => line !== "" || (index > 0 && lines[index - 1] !== ""))
    .join(`\n${indent}`)
    .trimEnd();
}

/** Escaped text as a heading's: a `#` at its end would be read as the heading's close and dropped. */
const heading = (escaped) => escaped.replace(/(^|\s)(#+)$/, "$1\\$2");

/** Session text for one Markdown table cell, its lines joined with `<br>`. */
function cell(text) {
  return (text ?? "")
    .split(LINE_BREAK)
    .map((line) => inline(line))
    .filter((line) => line !== "")
    .join("<br>");
}

/** An https URL as a Markdown link destination that nothing in it can end or split. */
const destination = (url) => url.replace(/[|()<>\\`"\s]/g, (character) => `%${character.charCodeAt(0).toString(16).toUpperCase().padStart(2, "0")}`);

function structureLine(item) {
  const parts = [];
  if (item.shulgin !== null) parts.push(SHULGIN_GLYPHS[item.shulgin]);
  if (item.worked !== null) parts.push(WORKED_WORDS[item.worked]);
  if (item.mood !== null) parts.push(`mood ${signed(item.mood)}`);
  if (item.energy !== null) parts.push(`energy ${signed(item.energy)}`);
  if (item.social !== null) parts.push(`social ${signed(item.social)}`);
  if (item.heartRate !== null) parts.push(`♥ ${item.heartRate}`);
  return parts.join(" · ");
}

function clockFormatters(model, options) {
  if (model.startEpoch === null) return null;
  const locale = options.locale ?? "en-US";
  const zone = options.timeZone;
  const time = new Intl.DateTimeFormat(locale, { hour: "numeric", minute: "2-digit", timeZone: zone });
  const date = new Intl.DateTimeFormat(locale, { dateStyle: "long", timeZone: zone });
  const at = (seconds) => new Date((model.startEpoch + seconds) * 1000);
  return { time: (seconds) => time.format(at(seconds)), date: () => date.format(at(0)) };
}

function substancesInOrder(model) {
  const seen = new Set();
  return model.doses
    .slice()
    .sort((a, b) => a.tSec - b.tSec)
    .map((item) => item.name)
    .filter((name) => !seen.has(name) && seen.add(name))
    .map((name) => inline(name));
}

function doseTable(model, clock) {
  const out = [clock ? "| T+ | Time | Substance | Dose | Route |" : "| T+ | Substance | Dose | Route |"];
  out.push(clock ? "|---|---|---|---|---|" : "|---|---|---|---|");
  for (const item of model.doses.slice().sort((a, b) => a.tSec - b.tSec)) {
    const cells = [tPlus(item.tSec)];
    if (clock) cells.push(clock.time(item.tSec));
    cells.push(cell(item.name), cell(item.amountText ?? "?"), cell(item.routeText ?? "–"));
    out.push(`| ${cells.join(" | ")} |`);
  }
  return out;
}

function courseTable(model, clock) {
  const modeled = model.doses.filter((item) => item.phases !== null).sort((a, b) => a.tSec - b.tSec);
  if (modeled.length === 0) return [];
  const when = (seconds) => (clock ? clock.time(seconds) : tPlus(seconds));
  const out = [
    "## Modeled course",
    "",
    `Population-median phase boundaries for each dose, as ${clock ? "clock times" : "T+ offsets"}. They show what was expected, to read the notes against.`,
    "",
    `| Substance | ${PHASE_COLUMNS.map(([name]) => name).join(" | ")} |`,
    `|---${"|---".repeat(PHASE_COLUMNS.length)}|`,
  ];
  for (const item of modeled) {
    const cells = PHASE_COLUMNS.map(([, key]) => (key === "onsetEnd" && item.phases.onsetEnd <= 0 ? "–" : when(item.tSec + item.phases[key])));
    out.push(`| ${cell(item.name)} | ${cells.join(" | ")} |`);
  }
  out.push("");
  return out;
}

/**
 * The session as a Markdown record: interactions, doses, notes, elimination and the measured
 * findings, numbers and tables only. `options.locale` and `options.timeZone` format clock times.
 */
export function sessionMarkdown(model, options = {}) {
  const clock = clockFormatters(model, options);
  const when = (seconds) => (clock ? `${tPlus(seconds)} (${clock.time(seconds)})` : tPlus(seconds));
  const out = [`# ${model.title === null ? "Piru session" : heading(inline(model.title))}`, ""];
  if (model.summary !== null) out.push(block(model.summary), "");
  out.push(clock ? `- **Session started:** ${clock.date()}, ${clock.time(0)}` : "- **Times:** from the first dose (T+)");
  out.push(`- **Doses:** ${model.doses.length}`, "");

  if (model.classWarnings.length > 0) {
    for (const item of model.classWarnings) {
      const pair = [item.a, item.b].filter((name) => name !== null).map((name) => inline(name)).join(" + ");
      const head = item.severity === null ? "" : `**${SEVERITY_WORDS[item.severity]}:** `;
      const words = [pair, inline(item.detail)].filter((part) => part !== "").join(": ");
      out.push(`> ${head}${head === "" ? blockStart(words) : words}`);
    }
    out.push("");
  }

  if (model.doses.length > 0) out.push("## Doses", "", ...doseTable(model, clock), "");
  out.push(...courseTable(model, clock));

  if (model.notes.length > 0) {
    out.push("## Notes", "");
    for (const item of model.notes.slice().sort((a, b) => a.tSec - b.tSec)) {
      let head = `**${when(item.tSec)}**`;
      if (item.kind === "checkIn") head += " · check-in";
      if (item.kind === "summary") head += " · summary";
      const structure = structureLine(item);
      if (structure !== "") head += ` · ${structure}`;
      out.push(`- ${head}`);
      if (item.text !== null) out.push(`  ${block(item.text, "  ")}`);
      if (item.descriptors.length > 0) out.push(`  _${item.descriptors.map((descriptor) => inline(descriptor.name)).join(" · ")}_`);
    }
    out.push("");
  }

  if (model.eliminations.length > 0) {
    out.push("## Elimination", "", "| Substance | Half-life | Peak amount | 50% gone | 90% gone | Cleared |", "|---|---|---|---|---|---|");
    for (const item of model.eliminations) {
      const name = cell(item.name) + (item.doseCount > 1 ? ` (×${item.doseCount})` : "");
      const halfLife = item.model === "zeroOrder" ? "zero-order" : item.halfLifeMin === null ? "—" : durationText(item.halfLifeMin * 60);
      const peak = item.peakAmount === null ? "—" : cell(amountText(item.peakAmount, item.unit));
      const at = (seconds) => (seconds === null ? "—" : when(seconds));
      out.push(`| ${name} | ${halfLife} | ${peak} | ${at(item.t50Sec)} | ${at(item.t90Sec)} | ${at(item.clearedSec)} |`);
    }
    out.push("");
  }

  if (model.pkFindings.length > 0) {
    out.push("## Pharmacokinetic findings", "", "| Substance | With | Mechanism | Measured effect | Source |", "|---|---|---|---|---|");
    for (const item of model.pkFindings) {
      const source =
        item.source === null ? ""
        : item.source.url === null ? cell(item.source.label)
        : `[${cell(item.source.label)}](${destination(item.source.url)})`;
      out.push(`| ${cell(item.subject)} | ${cell(item.with)} | ${cell(item.mechanism)} | ${cell(item.effect)} | ${source} |`);
    }
    out.push("");
  }

  out.push("---", "*Model estimates. Individual clearance varies. Not medical advice.*");
  return out.join("\n");
}

/**
 * The session as the report people share: what was taken, every note at its T+ offset, the
 * descriptors by domain with the moment each was first noted, then the summary.
 */
export function tripReportMarkdown(model, options = {}) {
  const clock = clockFormatters(model, options);
  const substances = substancesInOrder(model).join(" + ");
  const notes = model.notes.filter((item) => item.kind !== "summary").sort((a, b) => a.tSec - b.tSec);
  const headline = model.title !== null ? inline(model.title) : substances === "" ? "Trip report" : substances;
  const out = [clock ? `# ${headline} · ${clock.date()}` : `# ${heading(headline)}`, ""];
  if (model.title !== null && substances !== "") out.push(`**${substances}**`, "");

  const facts = [];
  if (clock) facts.push(`Started ${clock.time(0)}`);
  facts.push(model.doses.length === 1 ? "1 entry" : `${model.doses.length} entries`);
  facts.push(notes.length === 1 ? "1 note" : `${notes.length} notes`);
  if (notes.length > 0) facts.push(`last note at ${tPlus(notes[notes.length - 1].tSec)}`);
  out.push(facts.join(" · "), "");

  if (model.doses.length > 0) out.push("## Doses", "", ...doseTable(model, clock), "");
  out.push(...courseTable(model, clock));

  if (notes.length > 0) {
    // Only the columns this session recorded.
    const hasWorked = notes.some((item) => item.worked !== null);
    const hasShulgin = notes.some((item) => item.shulgin !== null);
    const hasMoodEnergy = notes.some((item) => item.mood !== null || item.energy !== null || item.heartRate !== null);
    const hasSocial = notes.some((item) => item.social !== null);
    const headers = ["T+"];
    if (clock) headers.push("Time");
    if (hasWorked) headers.push("Worked");
    if (hasShulgin) headers.push("Shulgin");
    if (hasMoodEnergy) headers.push("Mood / Energy");
    if (hasSocial) headers.push("Social");
    headers.push("Note");
    out.push("## Timeline", "", `| ${headers.join(" | ")} |`, `|${"---|".repeat(headers.length)}`);
    for (const item of notes) {
      const cells = [tPlus(item.tSec)];
      if (clock) cells.push(clock.time(item.tSec));
      if (hasWorked) cells.push(item.worked === null ? "" : WORKED_WORDS[item.worked]);
      if (hasShulgin) cells.push(item.shulgin === null ? "" : SHULGIN_GLYPHS[item.shulgin]);
      if (hasMoodEnergy) {
        let value = item.mood !== null || item.energy !== null ? `${item.mood === null ? "–" : signed(item.mood)} / ${item.energy === null ? "–" : signed(item.energy)}` : "";
        if (item.heartRate !== null) value += `${value === "" ? "" : " · "}♥ ${item.heartRate}`;
        cells.push(value);
      }
      if (hasSocial) cells.push(item.social === null ? "" : signed(item.social));
      const text = [];
      if (item.kind === "checkIn") text.push("**Check-in**");
      if (item.text !== null) text.push(cell(item.text));
      if (item.descriptors.length > 0) text.push(`_${item.descriptors.map((descriptor) => cell(descriptor.name)).join(" · ")}_`);
      cells.push(text.join("; "));
      out.push(`| ${cells.join(" | ")} |`);
    }
    out.push("");
  }

  const grouped = descriptorsByDomain({ notes });
  if (grouped.length > 0) {
    out.push("## Descriptors by domain", "", "First noted at the T+ shown. Vocabulary: SubFxOnEx.", "", "| Domain | Descriptor | First noted |", "|---|---|---|");
    for (const { domain, rows } of grouped) {
      for (const row of rows) out.push(`| ${cell(domain)} | ${cell(row.name)} | ${tPlus(row.tSec)} |`);
    }
    out.push("");
  }

  const summary = model.summary ?? model.notes.find((item) => item.kind === "summary")?.text ?? null;
  if (summary !== null) out.push("## Summary", "", block(summary), "");

  out.push("---", "", "_Not medical advice. A record of one session, written with Piru._");
  return out.join("\n");
}
