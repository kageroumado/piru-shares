// The normalizer against hostile JSON: whatever goes in, what comes out has the model's exact
// shape, within its caps and ranges, and nothing else.
import { test } from "node:test";
import assert from "node:assert/strict";
import { constants } from "node:buffer";
import { CAPS, MAX_OFFSET_SEC, ShareError, httpsURL, normalizeSnapshot } from "../static/assets/core.mjs";
import { sampleSession } from "./helpers.mjs";

// MARK: - The model's shape, as assertions

const isString = (max) => (value, path) => {
  assert.equal(typeof value, "string", path);
  assert.ok(value.length > 0 && value.length <= max, `${path} length ${value.length}`);
  assert.ok(!/[\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F-\u009F]/.test(value), `${path} holds a control character`);
};
const label = isString(CAPS.label);
const unit = isString(40);
const prose = isString(CAPS.text);
const nullable = (check) => (value, path) => value === null || check(value, path);
const bool = (value, path) => assert.equal(typeof value, "boolean", path);
const intIn = (min, max) => (value, path) => {
  assert.ok(Number.isInteger(value) && value >= min && value <= max, `${path} = ${value}`);
};
const offset = intIn(0, MAX_OFFSET_SEC);
const duration = intIn(1, MAX_OFFSET_SEC);
const oneOf = (...values) => (value, path) => assert.ok(values.includes(value), `${path} = ${value}`);
const color = (value, path) => {
  assert.ok(Array.isArray(value) && value.length === 3, path);
  for (const component of value) assert.ok(Number.isFinite(component) && component >= 0 && component <= 1, path);
};
const samples = (value, path) => {
  assert.ok(Array.isArray(value) && value.length >= 2 && value.length <= CAPS.samples, `${path} length`);
  for (const sample of value) assert.ok(Number.isInteger(sample) && sample >= 0 && sample <= 255, `${path} sample ${sample}`);
};
const tangents = (value, path) => assert.ok(value instanceof Float64Array && value.every(Number.isFinite), path);
const positive = (value, path) => assert.ok(Number.isFinite(value) && value > 0 && value <= 1e12, `${path} = ${value}`);
const listOf = (cap, check) => (value, path) => {
  assert.ok(Array.isArray(value) && value.length <= cap, `${path} length ${value?.length}`);
  value.forEach((item, index) => check(item, `${path}[${index}]`));
};
const shape = (fields) => (value, path) => {
  assert.equal(Object.getPrototypeOf(value), Object.prototype, `${path} prototype`);
  assert.deepEqual(Object.keys(value).sort(), Object.keys(fields).sort(), `${path} keys`);
  for (const [key, check] of Object.entries(fields)) check(value[key], `${path}.${key}`);
};

const phases = shape({ onsetEnd: offset, comeupEnd: offset, peakEnd: offset, offsetEnd: offset, afterEnd: offset });
const model = shape({
  lang: nullable((value, path) => assert.match(value, /^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$/, path)),
  timeMode: oneOf("relative", "clock"),
  startEpoch: nullable(intIn(946684800, 7258118400)),
  publishedHourEpoch: nullable(intIn(946684800, 7258118400)),
  isLive: bool,
  autoUpdate: bool,
  title: nullable(label),
  summary: nullable(prose),
  doses: listOf(CAPS.doses, shape({
    name: label, amountText: nullable(label), unknown: bool, routeText: nullable(label),
    tSec: offset, endSec: nullable(offset), color: nullable(color), background: bool, endsInSleep: bool,
    phases: nullable(phases),
    curve: nullable(shape({ durSec: duration, shapeOnly: bool, samples })),
  })),
  series: listOf(CAPS.lanes, shape({
    name: label, color: nullable(color), doseCount: intIn(1, 9999), startSec: offset, durSec: duration, samples, tangents,
  })),
  eliminations: listOf(CAPS.eliminations, shape({
    name: label, color: nullable(color), doseCount: intIn(1, 9999), model: oneOf("firstOrder", "zeroOrder", "unknown"),
    halfLifeMin: nullable(positive), unit: nullable(unit), startSec: nullable(offset), durSec: nullable(duration),
    peakAmount: nullable(positive), samples: nullable(samples), tangents: nullable(tangents),
    t50Sec: nullable(offset), t90Sec: nullable(offset), clearedSec: nullable(offset),
  })),
  classWarnings: listOf(CAPS.classWarnings, shape({
    severity: nullable(oneOf("caution", "unsafe", "dangerous")), a: nullable(label), b: nullable(label), detail: nullable(prose),
  })),
  pkFindings: listOf(CAPS.pkFindings, shape({
    subject: nullable(label), with: nullable(label), mechanism: nullable(prose), effect: nullable(prose),
    source: nullable(shape({
      label,
      url: nullable((value, path) => {
        assert.equal(new URL(value).protocol, "https:", path);
        assert.ok(value.length <= CAPS.url + 1, path);
      }),
    })),
  })),
  notes: listOf(CAPS.notes, shape({
    tSec: offset, kind: oneOf("observation", "checkIn", "summary"), text: nullable(prose),
    shulgin: nullable(intIn(0, 4)), mood: nullable(intIn(-3, 3)), energy: nullable(intIn(-3, 3)),
    social: nullable(intIn(-3, 3)), worked: nullable(intIn(-1, 1)),
    descriptors: listOf(CAPS.descriptors, shape({ name: label, domain: nullable(label) })),
    heartRate: nullable(intIn(20, 300)),
  })),
  spanSec: intIn(60, MAX_OFFSET_SEC),
});

function check(json) {
  const normalized = normalizeSnapshot(json);
  model(normalized, "model");
  assert.equal({}.polluted, undefined, "Object.prototype was written to");
  assert.equal([].polluted, undefined, "Array.prototype was written to");
  return normalized;
}

// MARK: - Hostile values

const JUNK = [
  null, true, false, 0, -1, 1.5, -0, 1e308, -1e308, Number.MAX_SAFE_INTEGER + 2, NaN, Infinity, -Infinity,
  "", " ", "x", "NaN", "Infinity", "-Infinity", "1e999", "null", "0", "<img src=x onerror=alert(1)>",
  "\u0000\u0001\u2028\u202e", "\ud800", "a\ud83d", "__proto__", "constructor",
  [], [null], [[]], [[[[]]]], [1, 2, 3], ["a", "b", "c"], [NaN, NaN, NaN], [0.5, 0.5], [0.5, 0.5, 0.5, 0.5],
  {}, { length: 3 }, { 0: 1, 1: 2, length: 2 }, { toString: 1, valueOf: 2, hasOwnProperty: 3 },
  JSON.parse('{"__proto__":{"polluted":1}}'), JSON.parse('{"constructor":{"prototype":{"polluted":1}}}'),
  JSON.parse("1e999"), JSON.parse("-1e999"),
];

/** Every path to a value inside `value`, containers included. */
function paths(value, prefix = []) {
  const out = [prefix];
  if (value !== null && typeof value === "object") {
    for (const key of Object.keys(value)) out.push(...paths(value[key], [...prefix, key]));
  }
  return out;
}

function replaced(root, path, replacement) {
  const copy = structuredClone(root);
  let node = copy;
  for (let i = 0; i < path.length - 1; i++) node = node[path[i]];
  node[path[path.length - 1]] = replacement;
  return copy;
}

test("the sample session normalizes to the model's shape", () => {
  const normalized = check(sampleSession());
  assert.equal(normalized.title, "Saturday session");
  assert.equal(normalized.doses.length, 3);
  assert.equal(normalized.series.length, 1);
  assert.equal(normalized.eliminations.length, 2);
  assert.equal(normalized.eliminations[1].samples, null);
  assert.equal(normalized.notes.length, 2);
  assert.equal(normalized.spanSec, 27000);
  assert.deepEqual(normalized.pkFindings[0].source, { label: "pmid:15784655", url: "https://pubmed.ncbi.nlm.nih.gov/15784655/" });
});

test("every field replaced by every kind of junk still gives a valid model", () => {
  const base = sampleSession();
  let runs = 0;
  for (const path of paths(base)) {
    if (path.length === 0) continue;
    for (const junk of JUNK) {
      const hostile = replaced(base, path, junk);
      try {
        check(hostile);
      } catch (error) {
        // Only `v` and `kind` may refuse the whole session.
        if (!(error instanceof ShareError)) throw new Error(`${path.join(".")} = ${String(JSON.stringify(junk))}: ${error.stack}`);
        assert.ok(path.length === 1 && (path[0] === "v" || path[0] === "kind"), `${path.join(".")} refused the session`);
      }
      runs++;
    }
  }
  assert.ok(runs > 5000, `only ${runs} cases ran`);
});

test("every field removed still gives a valid model", () => {
  const base = sampleSession();
  for (const path of paths(base)) {
    if (path.length === 0 || path[0] === "v" || path[0] === "kind") continue;
    const copy = structuredClone(base);
    let node = copy;
    for (let i = 0; i < path.length - 1; i++) node = node[path[i]];
    if (Array.isArray(node)) node.splice(path[path.length - 1], 1);
    else delete node[path[path.length - 1]];
    check(copy);
  }
});

test("anything that is not a version 1 session is refused whole", () => {
  for (const junk of [...JUNK, undefined, () => {}, Symbol("x"), new Map(), new Date()]) {
    assert.throws(() => normalizeSnapshot(junk), ShareError);
  }
  assert.throws(() => normalizeSnapshot({ v: 1 }), { code: "unreadable" });
  assert.throws(() => normalizeSnapshot({ kind: "piru-public-session" }), { code: "unreadable" });
  assert.throws(() => normalizeSnapshot({ v: 2, kind: "piru-public-session" }), { code: "newer" });
  assert.throws(() => normalizeSnapshot({ v: 1e300, kind: "anything" }), { code: "newer" });
  assert.throws(() => normalizeSnapshot({ v: Infinity, kind: "piru-public-session" }), { code: "unreadable" });
  assert.throws(() => normalizeSnapshot(JSON.parse('{"__proto__":{"v":1,"kind":"piru-public-session"}}')), { code: "unreadable" });
  assert.throws(() => normalizeSnapshot(Object.create({ v: 1, kind: "piru-public-session" })), { code: "unreadable" });
  const throwing = new Proxy({}, { getOwnPropertyDescriptor() { throw new Error("trap"); } });
  assert.throws(() => normalizeSnapshot(throwing), { code: "unreadable" });
  check({ v: 1, kind: "piru-public-session" });
});

test("an empty session is a valid model", () => {
  const normalized = check({ v: 1, kind: "piru-public-session" });
  assert.deepEqual(normalized.doses, []);
  assert.equal(normalized.timeMode, "relative");
  assert.equal(normalized.spanSec, 60);
});

test("huge arrays are cut at their caps without being walked", () => {
  const base = sampleSession();
  const million = (item) => new Array(1_000_000).fill(item);
  const started = performance.now();
  const normalized = check({
    ...base,
    doses: million(base.doses[0]),
    lanes: million(base.lanes[0]),
    eliminations: million(base.eliminations[0]),
    classWarnings: million(base.classWarnings[0]),
    pkFindings: million(base.pkFindings[0]),
    notes: million({ ...base.notes[0], descriptors: million(base.notes[0].descriptors[0]) }),
  });
  assert.equal(normalized.doses.length, CAPS.doses);
  assert.equal(normalized.series.length, CAPS.lanes);
  assert.equal(normalized.eliminations.length, CAPS.eliminations);
  assert.equal(normalized.classWarnings.length, CAPS.classWarnings);
  assert.equal(normalized.pkFindings.length, CAPS.pkFindings);
  assert.equal(normalized.notes.length, CAPS.notes);
  assert.equal(normalized.notes[0].descriptors.length, CAPS.descriptors);
  assert.ok(performance.now() - started < 2000, "normalizing took too long");
});

test("a sparse array a billion long costs nothing", () => {
  const sparse = [];
  sparse.length = 4_000_000_000;
  const normalized = check({ ...sampleSession(), doses: sparse, notes: sparse, lanes: sparse });
  assert.deepEqual(normalized.doses, []);
});

test("a curve with too many, too few or non-numeric samples is no curve", () => {
  const base = sampleSession();
  const withSamples = (value) => {
    const copy = structuredClone(base);
    copy.doses[0].curve.samples = value;
    copy.lanes[0].samples = value;
    copy.eliminations[0].samples = value;
    return check(copy);
  };
  for (const bad of [new Array(257).fill(1), new Array(1_000_000).fill(1), [1], [], [1, "2"], [1, null], [1, NaN], [1, Infinity], [[1], [2]]]) {
    const normalized = withSamples(bad);
    assert.equal(normalized.doses[0].curve, null);
    // The first dose keeps its place in the list, and the second dose's curve still draws.
    assert.equal(normalized.doses.length, 3);
    assert.equal(normalized.series[0].samples.length, 14);
    assert.equal(normalized.eliminations[0].samples, null);
    assert.equal(normalized.eliminations[0].peakAmount, null);
  }
  const clamped = withSamples([-5, 0.4, 0.6, 254.6, 300, 1e300, -1e300]);
  assert.deepEqual(clamped.doses[0].curve.samples, [0, 0, 1, 255, 255, 255, 0]);
  assert.equal(withSamples(new Array(256).fill(7)).series[0].samples.length, 256);
});

test("numbers are clamped into range or dropped", () => {
  const base = sampleSession();
  const dose = (patch) => check({ ...base, doses: [{ ...base.doses[0], ...patch }] }).doses[0];
  assert.equal(dose({ tSec: -500 }).tSec, 0);
  assert.equal(dose({ tSec: 1e300 }).tSec, MAX_OFFSET_SEC);
  assert.equal(dose({ tSec: 59.6 }).tSec, 60);
  assert.equal(dose({ tSec: NaN }), undefined);
  assert.equal(dose({ tSec: Infinity }), undefined);
  assert.equal(dose({ tSec: "0" }), undefined);
  assert.equal(dose({ endSec: 0 }).endSec, null, "an end before the start");
  assert.equal(dose({ tSec: 10, endSec: 3600 }).endSec, 3600);
  assert.deepEqual(dose({ color: [2, -1, 0.5] }).color, [1, 0, 0.5]);
  assert.equal(dose({ color: [1, 1] }).color, null);
  assert.equal(dose({ color: [1, 1, 1, 1] }).color, null);
  assert.equal(dose({ color: ["1", 1, 1] }).color, null);
  assert.equal(dose({ color: [NaN, 1, 1] }).color, null);
  assert.equal(dose({ color: "red" }).color, null);
  assert.equal(dose({ color: "#E05A8E" }).color, null);
  assert.equal(dose({ color: "red;background:url(https://evil.example/)" }).color, null);
  assert.deepEqual(dose({ phases: { onsetEnd: 500, comeupEnd: 100, peakEnd: -3, offsetEnd: 1e300, afterEnd: 7 } }).phases, {
    onsetEnd: 500, comeupEnd: 500, peakEnd: 500, offsetEnd: MAX_OFFSET_SEC, afterEnd: MAX_OFFSET_SEC,
  });
  assert.equal(dose({ phases: { onsetEnd: 1, comeupEnd: 2, peakEnd: 3, offsetEnd: 4 } }).phases, null);
  assert.equal(dose({ curve: { durSec: 0, samples: [1, 2] } }).curve, null);
  assert.equal(dose({ curve: { durSec: -5, samples: [1, 2] } }).curve, null);
  assert.equal(dose({ amountText: null, amount: 12.5, unit: "mg" }).amountText, "12.5 mg");
  assert.equal(dose({ amountText: null, amount: 1e300, unit: "mg" }).amountText, null);
  assert.equal(dose({ amountText: null, amount: -1, unit: "mg" }).amountText, null);
  assert.equal(dose({ amountText: null, amount: 0.000001234, unit: null }).amountText, "0.000001234");

  const note = (patch) => check({ ...base, notes: [{ ...base.notes[0], ...patch }] }).notes[0];
  assert.equal(note({ shulgin: 5 }).shulgin, null);
  assert.equal(note({ shulgin: 2.5 }).shulgin, null);
  assert.equal(note({ mood: -4 }).mood, null);
  assert.equal(note({ mood: "2" }).mood, null);
  assert.equal(note({ worked: 2 }).worked, null);
  assert.equal(note({ heartRate: 96.4 }).heartRate, 96);
  assert.equal(note({ heartRate: 1e9 }).heartRate, null);
  assert.equal(note({ heartRate: -60 }).heartRate, null);
  assert.equal(note({ kind: "<script>" }).kind, "observation");
  assert.equal(check({ ...base, notes: [{ tSec: 5 }] }).notes.length, 0, "a note with nothing in it");

  assert.equal(check({ ...base, timeMode: "clock", startEpoch: null }).timeMode, "relative");
  assert.equal(check({ ...base, timeMode: "clock", startEpoch: 1e300 }).timeMode, "relative");
  assert.equal(check({ ...base, timeMode: "clock", startEpoch: -1 }).timeMode, "relative");
  assert.equal(check({ ...base, timeMode: "clock", startEpoch: 1766696400.9 }).startEpoch, 1766696400);
  assert.equal(check({ ...base, timeMode: "relative", startEpoch: 1766696400 }).startEpoch, null);
  assert.equal(check({ ...base, isLive: "true", autoUpdate: 1 }).isLive, false);
  assert.equal(check({ ...base, lang: "zh-Hans" }).lang, "zh-Hans");
  assert.equal(check({ ...base, lang: 'en" onload="x' }).lang, null);
});

test("strings are cut, cleaned and never trusted for length", () => {
  const base = sampleSession();
  const long = "é".repeat(10_000);
  const normalized = check({ ...base, title: long, summary: long, notes: [{ tSec: 0, text: long }] });
  assert.equal(normalized.title.length, CAPS.label);
  assert.equal(normalized.summary.length, CAPS.text);
  assert.equal(normalized.notes[0].text.length, CAPS.text);

  const pair = "😀".repeat(5000);
  const cut = check({ ...base, title: `x${pair}`, summary: `x${pair}` });
  assert.ok(cut.title.isWellFormed(), "a cut left half a surrogate pair");
  assert.ok(cut.summary.isWellFormed());

  const cleaned = check({ ...base, title: " a\u0000b\tc\nd\r\ne\u2028f\u0007 ", summary: " a\u0000b\tc\r\nd\re\u2028f " });
  assert.equal(cleaned.title, "ab c d ef");
  assert.equal(cleaned.summary, "ab\tc\nd\nef");
  assert.equal(check({ ...base, title: " \u0000\n " }).title, null);
});

test("the longest string the engine can hold is cut without being copied or scanned", () => {
  // V8 refuses strings past 2^29 - 24 characters, so that is the largest a field can be.
  let enormous;
  try {
    enormous = "a".repeat(constants.MAX_STRING_LENGTH);
  } catch {
    enormous = "a".repeat(2 ** 27);
  }
  const base = sampleSession();
  const started = performance.now();
  const normalized = check({
    ...base, title: enormous, summary: enormous, lang: enormous,
    doses: [{ ...base.doses[0], name: enormous, unit: enormous, amountText: enormous, routeText: enormous }],
    notes: [{ tSec: 0, text: enormous, kind: enormous, descriptors: [{ name: enormous, domain: enormous }] }],
    pkFindings: [{ subject: enormous, with: enormous, mechanism: enormous, effect: enormous, source: { label: enormous, url: enormous } }],
    classWarnings: [{ severity: enormous, a: enormous, b: enormous, detail: enormous }],
  });
  assert.ok(performance.now() - started < 1000, "an enormous string was walked");
  assert.equal(normalized.title.length, CAPS.label);
  assert.equal(normalized.notes[0].text.length, CAPS.text);
  assert.equal(normalized.pkFindings[0].source.url, null);
  assert.equal(normalized.lang, null);
});

test("__proto__ and friends in the JSON are ordinary keys that nothing reads", () => {
  const hostile = JSON.parse(`{
    "v": 1, "kind": "piru-public-session",
    "__proto__": { "polluted": 1, "title": "from proto" },
    "constructor": { "prototype": { "polluted": 1 } },
    "doses": [
      { "__proto__": { "name": "Proto", "tSec": 0 } },
      { "name": "Real", "tSec": 0, "__proto__": { "polluted": 1 }, "color": { "__proto__": [1, 1, 1], "length": 3 } },
      { "name": "__proto__", "tSec": 0 }
    ],
    "notes": [
      { "tSec": 0, "text": "n", "descriptors": [
        { "name": "__proto__", "domain": "__proto__" }, { "name": "constructor", "domain": "constructor" },
        { "name": "toString", "domain": "hasOwnProperty" }
      ] }
    ]
  }`);
  const normalized = check(hostile);
  assert.equal(normalized.title, null);
  assert.deepEqual(normalized.doses.map((dose) => dose.name), ["Real", "__proto__"]);
  assert.equal(normalized.doses[0].color, null);
  assert.equal(normalized.notes[0].descriptors.length, 3);
});

test("only a plain https URL survives as a link", () => {
  assert.equal(httpsURL("https://pubmed.ncbi.nlm.nih.gov/15784655/"), "https://pubmed.ncbi.nlm.nih.gov/15784655/");
  assert.equal(httpsURL("HTTPS://Example.com/a b"), "https://example.com/a%20b");
  for (const bad of [
    "javascript:alert(1)", "JaVaScRiPt:alert(1)", " javascript:alert(1)", "java\tscript:alert(1)", "data:text/html,<script>alert(1)</script>",
    "http://example.com/", "//example.com/", "/relative", "example.com", "ftp://example.com/", "blob:https://example.com/x",
    "https://user:pass@example.com/", "https://user@example.com/", "https://", "vbscript:x", "file:///etc/passwd",
    "about:blank", "", null, 5, {}, ["https://example.com/"], `https://example.com/${"a".repeat(3000)}`,
  ]) {
    assert.equal(httpsURL(bad), null, JSON.stringify(bad)?.slice(0, 60));
  }
  const base = sampleSession();
  const finding = (source) => check({ ...base, pkFindings: [{ ...base.pkFindings[0], source }] }).pkFindings[0].source;
  assert.deepEqual(finding({ label: "pmid:1", url: "javascript:alert(1)" }), { label: "pmid:1", url: null });
  assert.deepEqual(finding({ url: "https://doi.org/10.1/x" }), { label: "doi.org", url: "https://doi.org/10.1/x" });
  assert.equal(finding({ url: "javascript:alert(1)" }), null);
  assert.equal(finding("https://example.com/"), null);
});

test("a dose with a curve and no lane draws as a curve of its own", () => {
  const base = sampleSession();
  const normalized = check({ ...base, lanes: [] });
  assert.equal(normalized.series.length, 2);
  assert.deepEqual(normalized.series.map((item) => [item.name, item.startSec, item.durSec]), [["2-MMC", 0, 21600], ["2-MMC", 5400, 21600]]);
  // With its lane present, a substance's dose curves are not drawn beside it.
  assert.equal(check(base).series.length, 1);
});
