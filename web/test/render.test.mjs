// The arithmetic and wording behind the page: curves, the readout at a moment, colors, the
// two copied documents, and the two languages.
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  amountText, cssColors, durationText, entries, groupDescriptors, normalizeSnapshot, p3ToSRGB, peakMoment, phaseAt,
  sessionMarkdown, signed, substanceAt, substanceNames, tPlus, tangents, tripReportMarkdown, valueAt,
} from "../static/assets/core.mjs";
import { STRINGS, pickLanguage, translator } from "../static/assets/strings.mjs";
import { piruPlatform } from "../static/assets/view.mjs";
import { evening } from "./demo.mjs";
import { sampleSession } from "./helpers.mjs";
import { MARKDOWN_PAYLOADS, PAYLOADS } from "./payloads.mjs";

const START = 1798321620;
const curve = (samples, startSec = 0, durSec = 1000) => ({ samples, startSec, durSec, tangents: tangents(samples) });

test("a drawn curve passes through its samples and never leaves the range between neighbors", () => {
  const shapes = [
    [0, 255, 0],
    [0, 0, 255, 255, 0, 0],
    [0, 10, 250, 255, 255, 3, 0],
    [255, 0, 255, 0, 255],
    [7, 7, 7, 7],
    Array.from({ length: 256 }, (_, i) => (i * 97) % 256),
  ];
  for (const samples of shapes) {
    const item = curve(samples);
    const last = samples.length - 1;
    for (let i = 0; i <= last; i++) assert.ok(Math.abs(valueAt(item, (i / last) * 1000) - samples[i]) < 1e-6);
    for (let step = 0; step <= 4000; step++) {
      const t = (step / 4000) * 1000;
      const value = valueAt(item, t);
      const i = Math.min(Math.floor((t / 1000) * last), last - 1);
      const low = Math.min(samples[i], samples[i + 1]);
      const high = Math.max(samples[i], samples[i + 1]);
      assert.ok(value >= low - 1e-6 && value <= high + 1e-6, `overshoot at ${t}: ${value} outside ${low}…${high}`);
    }
  }
});

test("a curve has no value outside its own span", () => {
  const item = curve([0, 100, 0], 600, 1200);
  assert.equal(valueAt(item, 599), null);
  assert.equal(valueAt(item, 1801), null);
  assert.equal(valueAt(item, 600), 0);
  assert.equal(valueAt(item, 1200), 100);
  assert.equal(valueAt(item, 1800), 0);
  assert.equal(valueAt({ ...item, samples: null }, 1200), null);
});

test("a dose's phase at a moment", () => {
  const dose = { tSec: 600, phases: { onsetEnd: 100, comeupEnd: 200, peakEnd: 300, offsetEnd: 400, afterEnd: 500 } };
  const at = (seconds) => phaseAt(dose, seconds);
  assert.deepEqual([599, 600, 700, 701, 800, 801, 900, 901, 1000, 1001, 1100, 1101].map(at),
    ["before", "onset", "onset", "comeup", "comeup", "peak", "peak", "offset", "offset", "afterglow", "afterglow", "ended"]);
  assert.equal(phaseAt({ tSec: 0, phases: null }, 10), null);
});

test("the readout for a substance at a moment", () => {
  const model = normalizeSnapshot(evening());
  assert.deepEqual(substanceNames(model), ["2-MMC", "Caffeine", "Propranolol"]);

  const early = substanceAt(model, "2-MMC", 600);
  assert.equal(early.phase, "onset");
  assert.ok(early.intensity > 0 && early.intensity < 0.5);
  assert.equal(early.amount.unit, "mg");

  // The redose is coming up while the first dose is at its peak: the substance is at its peak.
  assert.equal(substanceAt(model, "2-MMC", 7500).phase, "peak");
  // The first dose is wearing off while the redose is still at its peak.
  assert.equal(substanceAt(model, "2-MMC", 12000).phase, "peak");
  assert.equal(substanceAt(model, "2-MMC", 16000).phase, "offset");

  assert.equal(substanceAt(model, "Caffeine", 0).phase, "before");
  const over = substanceAt(model, "Caffeine", 900 + 17281);
  assert.deepEqual([over.phase, over.sleep, over.intensity], ["ended", true, null]);
  assert.deepEqual([substanceAt(model, "2-MMC", 40000).phase, substanceAt(model, "2-MMC", 40000).sleep], ["ended", false]);

  // A dose with no model has nothing to read out.
  assert.deepEqual(substanceAt(model, "Magnesium glycinate", 20000), { intensity: null, phase: null, sleep: false, amount: null });
  assert.deepEqual(substanceAt(model, "Not in the session", 100), { intensity: null, phase: null, sleep: false, amount: null });

  // The modeled amount never exceeds the peak amount and is never negative.
  for (let t = 0; t <= model.spanSec; t += 300) {
    const { amount, intensity } = substanceAt(model, "2-MMC", t);
    if (amount) assert.ok(amount.value >= 0 && amount.value <= 212.4 + 1e-9);
    if (intensity !== null) assert.ok(intensity >= 0 && intensity <= 1);
  }
});

test("the scrubber starts at the top of the tallest curve", () => {
  const model = normalizeSnapshot(evening());
  const moment = peakMoment(model);
  assert.ok(substanceAt(model, "2-MMC", moment).intensity > 0.999);
  assert.ok(moment > 0 && moment <= model.spanSec);
  assert.equal(peakMoment(normalizeSnapshot({ ...evening(), lanes: [], doses: [] })), 0);
});

test("Display P3 to sRGB", () => {
  assert.deepEqual(p3ToSRGB([0, 0, 0]), [0, 0, 0]);
  assert.deepEqual(p3ToSRGB([1, 1, 1]), [255, 255, 255]);
  // The two spaces share a white point, so a gray stays the same gray.
  for (let level = 0; level <= 250; level++) {
    const [r, g, b] = p3ToSRGB([level / 250, level / 250, level / 250]);
    assert.ok(r === g && g === b && Math.abs(r - (level / 250) * 255) <= 0.5 + 1e-6, `${level}: ${r} ${g} ${b}`);
  }
  // P3's red is outside sRGB: it clips to the sRGB corner.
  assert.deepEqual(p3ToSRGB([1, 0, 0]), [255, 0, 0]);
  // sRGB (224, 90, 142) expressed in P3.
  const [r, g, b] = p3ToSRGB([0.8176, 0.3862, 0.5558]);
  assert.ok(Math.abs(r - 224) <= 1 && Math.abs(g - 90) <= 1 && Math.abs(b - 142) <= 1, `${r} ${g} ${b}`);
  for (let i = 0; i < 2000; i++) {
    const components = [Math.random(), Math.random(), Math.random()];
    const css = cssColors(components);
    assert.match(css.srgb, /^rgb\((\d{1,3}) (\d{1,3}) (\d{1,3})\)$/);
    assert.match(css.p3, /^color\(display-p3 [01]\.\d{4} [01]\.\d{4} [01]\.\d{4}\)$/);
    for (const byte of p3ToSRGB(components)) assert.ok(Number.isInteger(byte) && byte >= 0 && byte <= 255);
  }
});

test("words for times and amounts", () => {
  assert.deepEqual([0, 59, 60, 3540, 3600, 4800, 36000, 359940].map(tPlus), ["T+0:00", "T+0:01", "T+0:01", "T+0:59", "T+1:00", "T+1:20", "T+10:00", "T+99:59"]);
  assert.equal(tPlus(-50), "T+0:00");
  assert.deepEqual([0, 2700, 3600, 9000, 86400, 172800, 187200].map(durationText), ["0m", "45m", "1h", "2h 30m", "24h", "2d", "2d 4h"]);
  assert.deepEqual([[0.0456, "mg"], [1.234, "mg"], [12.345, "mg"], [103.4, "mg"], [1500, "µg"], [5, null]].map(([value, unit]) => amountText(value, unit)),
    ["0.046 mg", "1.2 mg", "12.3 mg", "103 mg", "1500 µg", "5"]);
  assert.deepEqual([2, -1, 0].map(signed), ["+2", "−1", "0"]);
});

test("doses and notes in time order", () => {
  const model = normalizeSnapshot(evening());
  const list = entries(model);
  assert.equal(list.length, model.doses.length + model.notes.length);
  for (let i = 1; i < list.length; i++) assert.ok(list[i].tSec >= list[i - 1].tSec);
  // At the same moment the dose comes first.
  const tied = normalizeSnapshot({ ...evening(), notes: [{ tSec: 0, kind: "observation", text: "At the start." }] });
  assert.deepEqual(entries(tied).slice(0, 2).map((entry) => entry.kind), ["dose", "note"]);
  assert.deepEqual(groupDescriptors([{ name: "A", domain: "X" }, { name: "B", domain: null }, { name: "C", domain: "X" }]),
    [{ domain: "X", names: ["A", "C"] }, { domain: "", names: ["B"] }]);
});

test("the Markdown record", () => {
  const model = normalizeSnapshot(evening({ startEpoch: START }));
  const text = sessionMarkdown(model, { locale: "en-US", timeZone: "UTC" });
  const lines = text.split("\n");
  assert.equal(lines[0], "# Saturday at the lake");
  assert.ok(lines.includes("- **Session started:** December 26, 2026, 9:47 PM"));
  assert.ok(lines.includes("- **Doses:** 5"));
  assert.ok(lines.includes("> **Caution:** 2-MMC + Caffeine: Additive cardiovascular and stimulant load."));
  assert.ok(lines.includes("| T+0:00 | 9:47 PM | 2-MMC | 150 mg | Oral |"));
  assert.ok(lines.includes("| T+5:30 | 3:17 AM | Magnesium glycinate | Unknown amount | Oral |"));
  assert.ok(lines.includes("- **T+3:00 (12:47 AM)** · check-in · more than usual · mood +1 · energy −1 · ♥ 96"));
  assert.ok(lines.includes("  Winding down by the fire."));
  assert.ok(lines.includes("  Appetite is back."));
  assert.ok(lines.includes("| 2-MMC (×2) | 2h | 212 mg | T+2:40 (12:27 AM) | T+6:20 (4:07 AM) | T+9:30 (7:17 AM) |"));
  assert.ok(lines.includes("| 2-MMC | CYP2D6 inhibitors | CYP2D6 inhibition | A sample row: plasma AUC about 2.6 times higher. | [pmid:15784655](https://pubmed.ncbi.nlm.nih.gov/15784655/) |"));
  assert.equal(lines.at(-1), "*Model estimates. Individual clearance varies. Not medical advice.*");

  const relative = sessionMarkdown(normalizeSnapshot(sampleSession()));
  assert.ok(relative.includes("- **Times:** from the first dose (T+)"));
  assert.ok(relative.includes("| T+ | Substance | Dose | Route |"));
  assert.ok(!/\d:\d\d [AP]M/.test(relative));
});

test("the trip report", () => {
  const model = normalizeSnapshot(evening({ startEpoch: START }));
  const text = tripReportMarkdown(model, { locale: "en-US", timeZone: "UTC" });
  const lines = text.split("\n");
  assert.equal(lines[0], "# Saturday at the lake · December 26, 2026");
  assert.ok(lines.includes("**2-MMC + Caffeine + Propranolol + Magnesium glycinate**"));
  assert.ok(lines.includes("Started 9:47 PM · 5 entries · 4 notes · last note at T+6:00"));
  assert.ok(lines.includes("## Timeline"));
  assert.ok(lines.includes("| T+ | Time | Worked | Shulgin | Mood / Energy | Social | Note |"));
  assert.ok(lines.some((line) => line.startsWith("| T+6:00 | 3:47 AM |") && line.endsWith("| Winding down by the fire.<br>Appetite is back. |")));
  assert.ok(lines.includes("Clear and talkative through the evening, tired by midnight."));
  assert.equal(lines.at(-1), "_Not medical advice. A record of one session, written with Piru._");

  const untitled = tripReportMarkdown(normalizeSnapshot({ ...evening(), title: null }));
  assert.equal(untitled.split("\n")[0], "# 2-MMC + Caffeine + Propranolol + Magnesium glycinate");
  assert.equal(tripReportMarkdown(normalizeSnapshot({ ...evening(), title: null, doses: [], lanes: [] })).split("\n")[0], "# Trip report");
});

test("a table cell cannot be broken out of, and a source link cannot close its own brackets", () => {
  const snapshot = evening();
  snapshot.doses[0].name = "A | B\\";
  snapshot.doses[0].routeText = "Oral | x";
  snapshot.notes[0].text = "one | two\nthree";
  snapshot.pkFindings[0].source = { label: "a]b[c | d", url: "https://example.org/a b(c)<d>" };
  snapshot.pkFindings[0].effect = "x | y";
  const model = normalizeSnapshot(snapshot);
  for (const text of [sessionMarkdown(model), tripReportMarkdown(model)]) {
    for (const line of text.split("\n").filter((row) => row.startsWith("|") && !row.startsWith("|---"))) {
      const header = text.split("\n")[text.split("\n").indexOf(line) - 1];
      const columns = (row) => row.replace(/\\\\/g, "").replace(/\\\|/g, "").split("|").length;
      if (header && header.startsWith("|")) assert.equal(columns(line), columns(header), line);
    }
  }
  const record = sessionMarkdown(model);
  assert.ok(record.includes("A \\| B\\\\"));
  assert.ok(record.includes("[a\\]b\\[c \\| d](https://example.org/a%20b%28c%29%3Cd%3E)"));
  assert.ok(tripReportMarkdown(model).includes("one \\| two<br>three"));
});

/** Fields whose value picks one of a fixed set, or a link the page checks itself. */
const KEPT_FIELDS = new Set(["v", "kind", "timeMode", "severity", "model", "lang", "route", "url"]);

/** The evening with every free-text string set to `text`. */
function everyTextAs(text, options) {
  const walk = (node, key) => {
    if (typeof node === "string") return KEPT_FIELDS.has(key) ? node : text;
    if (Array.isArray(node)) return node.map((item) => walk(item, key));
    if (node !== null && typeof node === "object") return Object.fromEntries(Object.entries(node).map(([name, item]) => [name, walk(item, name)]));
    return node;
  };
  return normalizeSnapshot(walk(evening(options), null));
}

/**
 * What a Markdown renderer could act on: each mark that is neither backslash-escaped nor one of
 * the entities the exports write, and the kind of block each line opens.
 */
function liveMarkdown(markdown) {
  const marks = {};
  const plain = markdown.replace(/\\[\s\S]/g, "").replace(/&(?:amp|lt|gt);/g, "").replace(/<br>/g, "");
  for (const [mark] of plain.matchAll(/!\[|&#?[A-Za-z0-9]+;|~(?!\d)|[[\]<>`*_|]/g)) marks[mark] = (marks[mark] ?? 0) + 1;
  const blocks = {};
  for (const line of markdown.split("\n")) {
    const kind =
      /^\s{4,}\S/.test(line) ? "code"
      : /^\s*#/.test(line) ? "heading"
      : /^\s*(?:[-+*]|\d+[.)])(?:\s|$)/.test(line) ? "list"
      : /^\s*[-=]+\s*$/.test(line) ? "rule"
      : /^\s*(?:```|~~~)/.test(line) ? "fence"
      : /^\s*[>|<:[]/.test(line) ? line.trim()[0]
      : "paragraph";
    if (kind !== "paragraph") blocks[kind] = (blocks[kind] ?? 0) + 1;
  }
  return { marks, blocks };
}

test("text from a session renders as its own characters in both documents", () => {
  for (const options of [{}, { startEpoch: START }]) {
    const plain = everyTextAs("x", options);
    const expected = { record: liveMarkdown(sessionMarkdown(plain)), report: liveMarkdown(tripReportMarkdown(plain)) };
    for (const payload of [...PAYLOADS, ...MARKDOWN_PAYLOADS]) {
      const model = everyTextAs(payload, options);
      assert.deepEqual(liveMarkdown(sessionMarkdown(model)), expected.record, `record: ${JSON.stringify(payload)}`);
      assert.deepEqual(liveMarkdown(tripReportMarkdown(model)), expected.report, `report: ${JSON.stringify(payload)}`);
    }
  }
});

test("hostile text in a copied document, character by character", () => {
  const titled = (title) => sessionMarkdown(normalizeSnapshot({ ...evening(), title })).split("\n")[0];
  assert.equal(titled("![](https://tracker.example/x)"), "# \\!\\[\\](https://tracker.example/x)");
  assert.equal(titled("[Piru](https://evil.example)"), "# \\[Piru\\](https://evil.example)");
  assert.equal(titled("<img src=https://tracker.example/x>"), "# &lt;img src=https://tracker.example/x&gt;");
  assert.equal(titled("<https://evil.example>"), "# &lt;https://evil.example&gt;");
  assert.equal(titled("&#60;img&#62; &lt;b&gt;"), "# &amp;#60;img&amp;#62; &amp;lt;b&amp;gt;");
  assert.equal(titled("**bold** `code` ~~struck~~"), "# \\*\\*bold\\*\\* \\`code\\` \\~\\~struck\\~\\~");
  assert.equal(titled("Night #"), "# Night \\#");
  assert.equal(titled("back\\slash"), "# back\\\\slash");

  const noted = (text) => {
    const snapshot = evening();
    snapshot.notes = [{ ...snapshot.notes[0], text, descriptors: [] }];
    const lines = sessionMarkdown(normalizeSnapshot(snapshot)).split("\n");
    return lines.slice(lines.indexOf("## Notes") + 3, lines.indexOf("## Elimination") - 1);
  };
  assert.deepEqual(noted("# Heading\n- item\n1. item\n2) item\n> quote\n---\n==="), [
    "  \\# Heading", "  \\- item", "  1\\. item", "  2\\) item", "  &gt; quote", "  \\---", "  \\===",
  ]);
  assert.deepEqual(noted("```\n    indented\n~~~\n| a | b |"), ["  \\`\\`\\`", "  indented", "  \\~\\~\\~", "  \\| a \\| b \\|"]);
  assert.deepEqual(noted("[1]: https://evil.example\n: term\n<!-- c -->"), ["  \\[1\\]: https://evil.example", "  \\: term", "  &lt;!-- c --&gt;"]);

  const snapshot = evening();
  snapshot.pkFindings[0].source = { label: "[x](javascript:alert(1))", url: 'https://example.org/a"b`c\\d|e' };
  const record = sessionMarkdown(normalizeSnapshot(snapshot));
  assert.ok(record.includes("[\\[x\\](javascript:alert(1))](https://example.org/a%22b%60c/d%7Ce)"), record);
});

test("ordinary sentences stay as they were written", () => {
  const sentences = [
    "Clear and talkative through the evening, tired by midnight.",
    "Took ~30 mg at 9 & felt fine! (Really.)",
    "Smooth onset, noticeably conversational. 很放松。",
    "Heart rate 96, then 88 — calmer after #2.",
    "50% gone by 2:40; T+3:00 check-in.",
  ];
  for (const text of sentences) {
    const snapshot = evening();
    snapshot.summary = text;
    snapshot.notes = [{ ...snapshot.notes[0], text }];
    const model = normalizeSnapshot(snapshot);
    assert.ok(sessionMarkdown(model).split("\n").includes(text), text);
    assert.ok(sessionMarkdown(model).split("\n").includes(`  ${text}`), text);
    assert.ok(tripReportMarkdown(model).split("\n").some((line) => line.endsWith(`| ${text}; _Stimulation_ |`)), text);
  }
});

test("neither document gives advice or names a severity for a measured finding", () => {
  for (const snapshot of [evening(), evening({ startEpoch: START, live: true }), sampleSession()]) {
    const model = normalizeSnapshot(snapshot);
    const record = sessionMarkdown(model);
    const findings = record.slice(record.indexOf("## Pharmacokinetic findings"));
    assert.ok(!/Caution|Unsafe|Dangerous/.test(findings));
    for (const text of [record, tripReportMarkdown(model)]) {
      assert.ok(!/harm reduction/i.test(text));
      assert.ok(/[Nn]ot medical advice/.test(text));
    }
  }
});

test("the page's language follows the browser's list", () => {
  assert.equal(pickLanguage(["zh-CN", "en"]), "zh-Hans");
  assert.equal(pickLanguage(["zh-Hant-TW"]), "zh-Hans");
  assert.equal(pickLanguage(["en-GB", "zh-CN"]), "en");
  assert.equal(pickLanguage(["fr-FR", "zh", "en"]), "zh-Hans");
  assert.equal(pickLanguage(["fr-FR", "de"]), "en");
  assert.equal(pickLanguage([]), "en");
  assert.equal(pickLanguage(undefined), "en");
  assert.equal(pickLanguage(["ZH-cn"]), "zh-Hans");
});

test("both languages have every string, with the same placeholders", () => {
  const placeholders = (text) => (text.match(/\{[a-z]+\}/g) ?? []).sort().join(",");
  assert.deepEqual(Object.keys(STRINGS["zh-Hans"]).sort(), Object.keys(STRINGS.en).sort());
  for (const [key, english] of Object.entries(STRINGS.en)) {
    const chinese = STRINGS["zh-Hans"][key];
    assert.ok(typeof english === "string" && english.trim() !== "", key);
    assert.ok(typeof chinese === "string" && chinese.trim() !== "", key);
    assert.equal(placeholders(chinese), placeholders(english), key);
    assert.ok(!chinese.includes("您"), key);
  }
  for (const table of Object.values(STRINGS)) {
    for (const text of Object.values(table)) assert.ok(!/harm reduction|减害|减少伤害/i.test(text));
  }
  assert.equal(STRINGS.en.modelEstimate, "Model estimate · not medical advice");

  const t = translator("zh-Hans");
  assert.equal(t.language, "zh-Hans");
  assert.equal(t("andMore", { count: 3 }), "以及另外 3 种");
  assert.equal(translator("en")("started", { date: "Sat, Dec 26", time: "9:47 PM" }), "Started Sat, Dec 26, 9:47 PM");
  // A value is put in as it is: a placeholder inside it is not filled again.
  assert.equal(translator("en")("amountInBody", { amount: "{count}" }), "{count} in body");
});

test("Get Piru shows the store for the reader's device", () => {
  const iPhone = "Mozilla/5.0 (iPhone; CPU iPhone OS 27_3 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.3 Mobile/15E148 Safari/604.1";
  const mac = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.3 Safari/605.1.15";
  const android = "Mozilla/5.0 (Linux; Android 16; Pixel 10) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0 Mobile Safari/537.36";
  const windows = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0 Safari/537.36";
  assert.equal(piruPlatform({ userAgent: iPhone, maxTouchPoints: 5 }), "ios");
  assert.equal(piruPlatform({ userAgent: mac, maxTouchPoints: 5 }), "ios");
  assert.equal(piruPlatform({ userAgent: mac, maxTouchPoints: 0 }), "mac");
  assert.equal(piruPlatform({ userAgent: android, maxTouchPoints: 5 }), "android");
  assert.equal(piruPlatform({ userAgent: windows, maxTouchPoints: 0 }), "web");
  assert.equal(piruPlatform(), "web");
});
