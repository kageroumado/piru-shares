// Writes public-share-vectors.json beside this file. Run: node docs/protocol/vectors/generate.mjs
// Every input is fixed, so a run on the same Node version rewrites the same file. The deflated
// bytes come from Node's zlib; another deflate implementation gives other bytes for the same
// text, which is why a test opens these vectors and never compares its own deflate output.
import { createCipheriv, createHash } from "node:crypto";
import { deflateRawSync } from "node:zlib";
import { writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const BUCKETS = [4096, 16384, 65536];
const AAD_PREFIX = "piru-public-share/1|";
const ID_CONTEXT = "piru-public-share/1|id|";
const b64url = (bytes) => Buffer.from(bytes).toString("base64url");
const seq = (length, start) => Buffer.from(Array.from({ length }, (_, i) => (start + i * 7) & 0xff));
/** The id a manage token creates: the first 12 bytes of SHA-256(ID_CONTEXT ‖ token), base64url. */
const idFor = (token) => b64url(createHash("sha256").update(ID_CONTEXT, "utf8").update(token).digest().subarray(0, 12));

function seal({ name, token, key, nonce, json }) {
  const id = idFor(token);
  const deflated = deflateRawSync(Buffer.from(json, "utf8"), { level: 9 });
  const bucket = BUCKETS.find((size) => 4 + deflated.length <= size);
  if (!bucket) throw new Error(`${name}: too large for any bucket`);
  const frame = Buffer.alloc(bucket);
  frame.writeUInt32BE(deflated.length, 0);
  deflated.copy(frame, 4);
  const cipher = createCipheriv("aes-256-gcm", key, nonce);
  cipher.setAAD(Buffer.from(AAD_PREFIX + id, "utf8"));
  const sealed = Buffer.concat([cipher.update(frame), cipher.final()]);
  const wire = Buffer.concat([Buffer.from([0x01]), nonce, sealed, cipher.getAuthTag()]);
  return {
    name,
    manageTokenBase64URL: b64url(token),
    id,
    key: b64url(key),
    nonceHex: nonce.toString("hex"),
    link: `https://piruapp.com/s/${id}#${b64url(key)}`,
    json,
    deflatedBase64: deflated.toString("base64"),
    bucket,
    wireLength: wire.length,
    wireSHA256: createHash("sha256").update(wire).digest("hex"),
    wireBase64: wire.toString("base64"),
  };
}

const session = {
  v: 1,
  kind: "piru-public-session",
  app: "1.20",
  lang: "en",
  timeMode: "relative",
  startEpoch: null,
  publishedHourEpoch: 1766696400,
  isLive: false,
  autoUpdate: false,
  title: "Saturday session",
  summary: "Calm, clear headspace throughout.",
  doses: [
    {
      name: "2-MMC", amount: 150, unit: "mg", amountText: "150 mg", unknown: false, approximate: false,
      route: "oral", routeText: "Oral", tSec: 0, endSec: null, color: [0.878, 0.353, 0.557],
      background: false, endsInSleep: false,
      phases: { onsetEnd: 1200, comeupEnd: 3600, peakEnd: 9000, offsetEnd: 14400, afterEnd: 21600 },
      curve: { durSec: 21600, shapeOnly: false, samples: [0, 4, 18, 52, 110, 195, 248, 255, 240, 180, 95, 30, 8, 0] },
    },
    {
      name: "2-MMC", amount: 80, unit: "mg", amountText: "80 mg", unknown: false, approximate: false,
      route: "oral", routeText: "Oral", tSec: 5400, endSec: null, color: [0.878, 0.353, 0.557],
      background: false, endsInSleep: false,
      phases: { onsetEnd: 1200, comeupEnd: 3600, peakEnd: 9000, offsetEnd: 14400, afterEnd: 21600 },
      curve: { durSec: 21600, shapeOnly: false, samples: [0, 2, 10, 28, 58, 104, 132, 136, 128, 96, 50, 16, 4, 0] },
    },
    {
      name: "Caffeine", amount: null, unit: null, amountText: "Unknown amount", unknown: true, approximate: false,
      route: "oral", routeText: "Oral", tSec: 600, endSec: null, color: [0.412, 0.302, 0.224],
      background: false, endsInSleep: true, phases: null, curve: null,
    },
  ],
  lanes: [
    { name: "2-MMC", color: [0.878, 0.353, 0.557], doseCount: 2, startSec: 0, durSec: 27000,
      samples: [0, 6, 30, 90, 180, 246, 255, 250, 238, 214, 170, 120, 70, 30, 8, 0] },
  ],
  eliminations: [
    { name: "2-MMC", color: [0.878, 0.353, 0.557], doseCount: 2, model: "firstOrder", halfLifeMin: 120, unit: "mg",
      startSec: 0, durSec: 36000, peakAmount: 212.4, t50Sec: 9600, t90Sec: 22800, clearedSec: 34200,
      samples: [0, 80, 160, 210, 255, 190, 120, 62, 24, 6] },
    { name: "Caffeine", color: [0.412, 0.302, 0.224], doseCount: 1, model: "unknown", halfLifeMin: null, unit: null,
      startSec: 600, durSec: 36000, peakAmount: null, t50Sec: null, t90Sec: null, clearedSec: null, samples: null },
  ],
  classWarnings: [
    { severity: "caution", a: "2-MMC", b: "Caffeine", detail: "Additive cardiovascular and stimulant load." },
  ],
  pkFindings: [
    { subject: "MDMA", with: "CYP2D6 inhibitors", mechanism: "CYP2D6 inhibition",
      effect: "Plasma AUC increased about 2.6 times.",
      source: { label: "pmid:15784655", url: "https://pubmed.ncbi.nlm.nih.gov/15784655/" } },
  ],
  notes: [
    { tSec: 3900, kind: "observation", text: "Smooth onset, noticeably conversational. 很放松。",
      shulgin: 2, mood: 2, energy: 2, social: 3, worked: null,
      descriptors: [{ name: "Empathy", domain: "Cognitive" }, { name: "Stimulation", domain: "Physical" }],
      heartRate: null },
    { tSec: 9000, kind: "checkIn", text: null, shulgin: null, mood: 1, energy: -1, social: null, worked: 1,
      descriptors: [], heartRate: 96 },
  ],
};

// A second session large enough to need the 16384 bucket: 60 notes whose text does not compress
// to nothing.
const long = structuredClone(session);
long.title = null;
long.notes = Array.from({ length: 60 }, (_, i) => ({
  tSec: 600 * i, kind: "observation",
  text: createHash("sha256").update(`note ${i}`).digest("base64") + " " +
    createHash("sha256").update(`more ${i}`).digest("base64"),
  shulgin: i % 5, mood: (i % 7) - 3, energy: null, social: null, worked: null, descriptors: [], heartRate: null,
}));

const manageToken = seq(32, 0x40);
const pow = { challenge: "AAAAAGlPq4D3q0Yb1cJx0G0m3m2q5r7Lk9wZc1hU", id: idFor(manageToken), bits: 16 };
for (let counter = 0; ; counter++) {
  const digest = createHash("sha256").update(`${pow.challenge}:${pow.id}:${counter}`, "utf8").digest();
  if (digest[0] === 0 && digest[1] === 0) {
    pow.solution = String(counter);
    pow.digestHex = digest.toString("hex");
    break;
  }
}

const offlineJSON = JSON.stringify({ ...session, notes: [], pkFindings: [] });
const vectors = {
  description:
    "Piru public share links, version 1. seal: opening wire (base64) with key and the AAD " +
    "'piru-public-share/1|' + id gives a frame; its first four bytes are the big-endian length of the " +
    "raw-DEFLATE data that follows, and inflating that gives json. A reader must also refuse each " +
    "vector after changing any one byte of the id, the nonce, the ciphertext, the tag or the first " +
    "byte. Every id is the one its manage token creates: base64url of the first 12 bytes of " +
    "SHA-256('piru-public-share/1|id|' ‖ token). manage: a token, the id it creates and the SHA-256 " +
    "the server stores for it. pow: SHA-256 of " +
    "challenge ':' id ':' solution (UTF-8) starts with `bits` zero bits. offline: a link whose " +
    "fragment is 'v1:' + base64url(raw-DEFLATE(json)).",
  aadPrefix: AAD_PREFIX,
  buckets: BUCKETS,
  wireLengths: BUCKETS.map((size) => size + 29),
  seal: [
    seal({ name: "session", token: manageToken, key: seq(32, 0x10), nonce: seq(12, 0xa0), json: JSON.stringify(session) }),
    seal({ name: "long-notes", token: seq(32, 0xc3), key: seq(32, 0x81), nonce: seq(12, 0x05), json: JSON.stringify(long) }),
  ],
  manage: {
    tokenBase64URL: b64url(manageToken),
    id: idFor(manageToken),
    hashHex: createHash("sha256").update(manageToken).digest("hex"),
  },
  pow,
  offline: {
    json: offlineJSON,
    link: "https://piruapp.com/s/#v1:" + deflateRawSync(Buffer.from(offlineJSON, "utf8"), { level: 9 }).toString("base64url"),
  },
};

const out = fileURLToPath(new URL("./public-share-vectors.json", import.meta.url));
writeFileSync(out, JSON.stringify(vectors, null, 2) + "\n");
console.log(out, vectors.seal.map((v) => `${v.name}:${v.wireLength}`).join(" "), "pow", pow.solution, "offline", vectors.offline.link.length);
