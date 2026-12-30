// Sessions for looking at the page and for the browser tests. The names, numbers and sentences
// here are fixtures: they exercise the layout and say nothing about any substance.

/** `count` samples of a curve that rises to `height`, holds, and falls: the shape of a dose. */
export function arc(count, height, { rise = 0.18, hold = 0.2 } = {}) {
  const smooth = (x) => x * x * (3 - 2 * x);
  return Array.from({ length: count }, (_, i) => {
    const x = i / (count - 1);
    const level = x < rise ? smooth(x / rise) : x < rise + hold ? 1 : 1 - smooth((x - rise - hold) / (1 - rise - hold));
    return Math.round(height * level);
  });
}

/** An elimination curve: quick rise, then first-order decay over the span. */
function decay(count, halfLives) {
  return Array.from({ length: count }, (_, i) => {
    const x = i / (count - 1);
    const absorbed = 1 - Math.exp(-x * 40);
    return Math.round(255 * absorbed * Math.exp(-x * halfLives * Math.LN2));
  });
}

const PINK = [0.878, 0.353, 0.557];
const BROWN = [0.62, 0.44, 0.3];
const TEAL = [0.25, 0.66, 0.68];
const GRAY = [0.55, 0.55, 0.6];

const phases = (scale) => ({
  onsetEnd: 1200 * scale, comeupEnd: 3600 * scale, peakEnd: 9000 * scale, offsetEnd: 14400 * scale, afterEnd: 21600 * scale,
});

/**
 * An evening with three modeled substances, a redose, a daily medication, a dose with no curve,
 * both kinds of interaction and four notes. `startEpoch` makes it a clock session; `live` makes
 * the link one that updates, and `upTo` keeps only what was logged by that many seconds in, as
 * a session still under way has it.
 */
export function evening({ startEpoch = null, live = false, upTo = Infinity } = {}) {
  const session = eveningSession({ startEpoch, live });
  session.doses = session.doses.filter((item) => item.tSec <= upTo);
  session.notes = session.notes.filter((item) => item.tSec <= upTo);
  return session;
}

function eveningSession({ startEpoch, live }) {
  return {
    v: 1,
    kind: "piru-public-session",
    app: "1.20",
    lang: "en",
    timeMode: startEpoch === null ? "relative" : "clock",
    startEpoch,
    publishedHourEpoch: startEpoch === null ? 1766696400 : startEpoch - (startEpoch % 3600),
    isLive: live,
    autoUpdate: live,
    title: "Saturday at the lake",
    summary: "Clear and talkative through the evening, tired by midnight.",
    doses: [
      { name: "2-MMC", amount: 150, unit: "mg", amountText: "150 mg", unknown: false, approximate: false, route: "oral", routeText: "Oral",
        tSec: 0, endSec: null, color: PINK, background: false, endsInSleep: false, phases: phases(1),
        curve: { durSec: 21600, shapeOnly: false, samples: arc(72, 255) } },
      { name: "Caffeine", amount: 80, unit: "mg", amountText: "80 mg", unknown: false, approximate: false, route: "oral", routeText: "Oral",
        tSec: 900, endSec: null, color: BROWN, background: false, endsInSleep: true, phases: phases(0.8),
        curve: { durSec: 17280, shapeOnly: false, samples: arc(72, 120, { rise: 0.12, hold: 0.25 }) } },
      { name: "Propranolol", amount: 20, unit: "mg", amountText: "20 mg", unknown: false, approximate: false, route: "oral", routeText: "Oral",
        tSec: 1800, endSec: null, color: TEAL, background: true, endsInSleep: false, phases: phases(1.3),
        curve: { durSec: 28080, shapeOnly: true, samples: arc(72, 90, { rise: 0.2, hold: 0.3 }) } },
      { name: "2-MMC", amount: 80, unit: "mg", amountText: "80 mg", unknown: false, approximate: false, route: "oral", routeText: "Oral",
        tSec: 5400, endSec: null, color: PINK, background: false, endsInSleep: false, phases: phases(1),
        curve: { durSec: 21600, shapeOnly: false, samples: arc(72, 136) } },
      { name: "Magnesium glycinate", amount: null, unit: null, amountText: "Unknown amount", unknown: true, approximate: false,
        route: "oral", routeText: "Oral", tSec: 19800, endSec: null, color: GRAY, background: false, endsInSleep: false, phases: null, curve: null },
    ],
    lanes: [
      { name: "2-MMC", color: PINK, doseCount: 2, startSec: 0, durSec: 27000,
        samples: arc(90, 255, { rise: 0.16, hold: 0.24 }) },
      { name: "Caffeine", color: BROWN, doseCount: 1, startSec: 900, durSec: 17280, samples: arc(72, 120, { rise: 0.12, hold: 0.25 }) },
      { name: "Propranolol", color: TEAL, doseCount: 1, startSec: 1800, durSec: 28080, samples: arc(72, 90, { rise: 0.2, hold: 0.3 }) },
    ],
    eliminations: [
      { name: "2-MMC", color: PINK, doseCount: 2, model: "firstOrder", halfLifeMin: 120, unit: "mg", startSec: 0, durSec: 36000,
        peakAmount: 212.4, t50Sec: 9600, t90Sec: 22800, clearedSec: 34200, samples: decay(80, 5) },
      { name: "Caffeine", color: BROWN, doseCount: 1, model: "firstOrder", halfLifeMin: 300, unit: "mg", startSec: 900, durSec: 72000,
        peakAmount: 78.5, t50Sec: 19800, t90Sec: 61200, clearedSec: 72900, samples: decay(80, 4) },
      { name: "Propranolol", color: TEAL, doseCount: 1, model: "firstOrder", halfLifeMin: 240, unit: "mg", startSec: 1800, durSec: 57600,
        peakAmount: 19.2, t50Sec: 16200, t90Sec: 49800, clearedSec: 59400, samples: decay(80, 4) },
      { name: "Magnesium glycinate", color: GRAY, doseCount: 1, model: "unknown", halfLifeMin: null, unit: null, startSec: 19800,
        durSec: 36000, peakAmount: null, t50Sec: null, t90Sec: null, clearedSec: null, samples: null },
    ],
    classWarnings: [
      { severity: "caution", a: "2-MMC", b: "Caffeine", detail: "Additive cardiovascular and stimulant load." },
      { severity: "unsafe", a: "Fixture A", b: "Fixture B", detail: "A sample row that shows how the unsafe level reads." },
    ],
    pkFindings: [
      { subject: "2-MMC", with: "CYP2D6 inhibitors", mechanism: "CYP2D6 inhibition", effect: "A sample row: plasma AUC about 2.6 times higher.",
        source: { label: "pmid:15784655", url: "https://pubmed.ncbi.nlm.nih.gov/15784655/" } },
    ],
    notes: [
      { tSec: 2700, kind: "observation", text: "First warmth in the chest. Music sounds wider.", shulgin: 1, mood: 1, energy: 1, social: null,
        worked: null, descriptors: [{ name: "Stimulation", domain: "Physical" }], heartRate: null },
      { tSec: 6300, kind: "observation", text: "Smooth onset, noticeably conversational. 很放松。", shulgin: 2, mood: 2, energy: 2, social: 3,
        worked: null, descriptors: [{ name: "Empathy", domain: "Cognitive" }, { name: "Stimulation", domain: "Physical" }, { name: "Focus", domain: "Cognitive" }],
        heartRate: null },
      { tSec: 10800, kind: "checkIn", text: null, shulgin: null, mood: 1, energy: -1, social: null, worked: 1, descriptors: [], heartRate: 96 },
      { tSec: 21600, kind: "observation", text: "Winding down by the fire.\nAppetite is back.", shulgin: null, mood: 1, energy: -2, social: 1,
        worked: null, descriptors: [], heartRate: null },
    ],
  };
}
