// Opening a link: the protocol vectors, every way a blob can be altered, and the inflate ceiling.
import { test } from "node:test";
import assert from "node:assert/strict";
import { deflateRawSync } from "node:zlib";
import { randomBytes } from "node:crypto";
import {
  INFLATE_LIMIT_BYTES, MAX_DEFLATED_BYTES, ShareError, base64urlDecode, inflateRaw, normalizeSnapshot,
  openOffline, openWire, parseLink,
} from "../static/assets/core.mjs";
import { base64url, frameOf, idFor, newLink, sampleSession, seal, sealFrame, vectors } from "./helpers.mjs";

const wireOf = (vector) => new Uint8Array(Buffer.from(vector.wireBase64, "base64"));
const keyOf = (vector) => base64urlDecode(vector.key);

async function codeOf(promise) {
  try {
    await promise;
  } catch (error) {
    assert.ok(error instanceof ShareError, `expected a ShareError, got ${error}`);
    return error.code;
  }
  return "opened";
}

test("each vector opens to the session it was sealed from", async () => {
  for (const vector of vectors.seal) {
    const model = await openWire(wireOf(vector), vector.id, keyOf(vector));
    assert.deepEqual(model, normalizeSnapshot(JSON.parse(vector.json)), vector.name);
  }
});

test("a vector's link parses to its id and key", () => {
  for (const vector of vectors.seal) {
    const url = new URL(vector.link);
    const link = parseLink(url.pathname, url.hash);
    assert.equal(link.kind, "sealed");
    assert.equal(link.id, vector.id);
    assert.deepEqual(link.key, keyOf(vector));
  }
});

test("changing any one byte of the first vector's blob refuses it", async () => {
  const vector = vectors.seal[0];
  const wire = wireOf(vector);
  const key = keyOf(vector);
  for (let i = 0; i < wire.length; i++) {
    const altered = wire.slice();
    altered[i] ^= 0x01;
    const code = await codeOf(openWire(altered, vector.id, key));
    assert.notEqual(code, "opened", `byte ${i}`);
  }
});

test("changing the version, nonce, ciphertext or tag of the long vector refuses it", async () => {
  const vector = vectors.seal[1];
  const wire = wireOf(vector);
  const key = keyOf(vector);
  const positions = new Set([0, wire.length - 17]);
  for (let i = 1; i <= 13; i++) positions.add(i);
  for (let i = 13; i < wire.length - 16; i += 97) positions.add(i);
  for (let i = wire.length - 16; i < wire.length; i++) positions.add(i);
  for (const i of positions) {
    for (const mask of [0x01, 0x80, 0xff]) {
      const altered = wire.slice();
      altered[i] ^= mask;
      assert.notEqual(await codeOf(openWire(altered, vector.id, key)), "opened", `byte ${i} ^ ${mask}`);
    }
  }
});

test("changing any character of the id refuses the blob", async () => {
  const vector = vectors.seal[0];
  for (let i = 0; i < vector.id.length; i++) {
    const replacement = vector.id[i] === "A" ? "B" : "A";
    const id = vector.id.slice(0, i) + replacement + vector.id.slice(i + 1);
    assert.equal(await codeOf(openWire(wireOf(vector), id, keyOf(vector))), "unreadable", `character ${i}`);
  }
});

test("changing any byte of the key refuses the blob", async () => {
  const vector = vectors.seal[0];
  for (let i = 0; i < 32; i++) {
    const key = keyOf(vector);
    key[i] ^= 0x10;
    assert.equal(await codeOf(openWire(wireOf(vector), vector.id, key)), "unreadable", `byte ${i}`);
  }
});

test("the version byte decides between a newer format and no share at all", async () => {
  const vector = vectors.seal[0];
  const cases = [[0x00, "unreadable"], [0x02, "newer"], [0x0f, "newer"], [0x10, "unreadable"], [0x3c, "unreadable"], [0xff, "unreadable"]];
  for (const [byte, expected] of cases) {
    const altered = wireOf(vector);
    altered[0] = byte;
    assert.equal(await codeOf(openWire(altered, vector.id, keyOf(vector))), expected, `0x${byte.toString(16)}`);
  }
});

test("a blob of any length but the three is refused", async () => {
  const vector = vectors.seal[0];
  const wire = wireOf(vector);
  const key = keyOf(vector);
  assert.equal(await codeOf(openWire(wire.subarray(0, wire.length - 1), vector.id, key)), "unreadable");
  assert.equal(await codeOf(openWire(new Uint8Array([...wire, 0]), vector.id, key)), "unreadable");
  assert.equal(await codeOf(openWire(new Uint8Array([1]), vector.id, key)), "unreadable");
  assert.equal(await codeOf(openWire(new Uint8Array(0), vector.id, key)), "unreadable");
  const oversized = new Uint8Array(65566);
  oversized[0] = 1;
  assert.equal(await codeOf(openWire(oversized, vector.id, key)), "tooLarge");
});

test("a frame whose length prefix lies is refused", async () => {
  const { id, key } = newLink();
  const deflated = deflateRawSync(Buffer.from(JSON.stringify(sampleSession())));
  for (const length of [0, 4093, 0xffffffff]) {
    const wire = sealFrame({ id, key, frame: frameOf(deflated, { length }) });
    assert.equal(await codeOf(openWire(wire, id, key)), "unreadable", `length ${length}`);
  }
  // A prefix one byte short cuts the deflate stream.
  const short = sealFrame({ id, key, frame: frameOf(deflated, { length: deflated.length - 1 }) });
  assert.equal(await codeOf(openWire(short, id, key)), "unreadable");
});

test("what is inside the seal must be deflate, UTF-8, JSON and a version 1 session", async () => {
  const { id, key } = newLink();
  const open = (bytes) => codeOf(openWire(sealFrame({ id, key, frame: frameOf(bytes) }), id, key));
  const deflate = (value) => deflateRawSync(Buffer.isBuffer(value) ? value : Buffer.from(value, "utf8"));

  assert.equal(await open(randomBytes(300)), "unreadable", "random bytes");
  assert.equal(await open(deflate(Buffer.from([0x7b, 0x22, 0xff, 0x22, 0x7d]))), "unreadable", "invalid UTF-8");
  assert.equal(await open(deflate(Buffer.from([0x22, 0xed, 0xa0, 0x80, 0x22]))), "unreadable", "an encoded surrogate");
  assert.equal(await open(deflate("{not json")), "unreadable");
  assert.equal(await open(deflate("[".repeat(200000))), "unreadable", "deep nesting");
  assert.equal(await open(deflate("null")), "unreadable");
  assert.equal(await open(deflate("[]")), "unreadable");
  assert.equal(await open(deflate('"piru-public-session"')), "unreadable");
  assert.equal(await open(deflate(JSON.stringify({ ...sampleSession(), v: 2 }))), "newer");
  assert.equal(await open(deflate(JSON.stringify({ ...sampleSession(), v: 1.5 }))), "newer");
  assert.equal(await open(deflate(JSON.stringify({ ...sampleSession(), v: "1" }))), "unreadable");
  assert.equal(await open(deflate(JSON.stringify({ ...sampleSession(), v: 0 }))), "unreadable");
  assert.equal(await open(deflate(JSON.stringify({ ...sampleSession(), kind: "piru-backup" }))), "unreadable");
  assert.equal(await open(deflate(JSON.stringify(sampleSession()))), "opened");
});

test("a zip bomb inside a valid seal is cut off just past 2 MiB", async () => {
  const { id, key } = newLink();
  // 60 MiB of zeros deflates to under 64 KiB, so it fits the largest bucket.
  const bomb = deflateRawSync(Buffer.alloc(60 * 1024 * 1024), { level: 9 });
  assert.ok(bomb.length <= MAX_DEFLATED_BYTES, `bomb is ${bomb.length} bytes`);
  const wire = sealFrame({ id, key, frame: frameOf(bomb) });
  await assert.rejects(openWire(wire, id, key), (error) => {
    assert.equal(error.code, "tooLarge");
    assert.ok(error.detail.read <= INFLATE_LIMIT_BYTES + 1024 * 1024, `read ${error.detail.read} bytes before stopping`);
    return true;
  });
});

test("a larger bomb costs no more: the stream is cancelled, never drained", async () => {
  const bomb = deflateRawSync(Buffer.alloc(512 * 1024 * 1024), { level: 1 });
  const before = process.memoryUsage().arrayBuffers;
  await assert.rejects(inflateRaw(new Uint8Array(bomb)), (error) => {
    assert.equal(error.code, "tooLarge");
    assert.ok(error.detail.read <= INFLATE_LIMIT_BYTES + 1024 * 1024, `read ${error.detail.read} bytes before stopping`);
    return true;
  });
  const grown = process.memoryUsage().arrayBuffers - before;
  assert.ok(grown < 64 * 1024 * 1024, `buffers grew by ${grown} bytes`);
});

test("inflate returns exactly what was deflated, up to the ceiling", async () => {
  for (const size of [1, 1000, 70000, INFLATE_LIMIT_BYTES]) {
    const data = randomBytes(size);
    assert.deepEqual(Buffer.from(await inflateRaw(new Uint8Array(deflateRawSync(data)))), data, `size ${size}`);
  }
  const over = deflateRawSync(Buffer.alloc(INFLATE_LIMIT_BYTES + 1));
  assert.equal(await codeOf(inflateRaw(new Uint8Array(over))), "tooLarge");
  assert.equal(await codeOf(inflateRaw(new Uint8Array([0xff, 0xff, 0xff]))), "unreadable");
  const whole = deflateRawSync(randomBytes(5000));
  assert.equal(await codeOf(inflateRaw(new Uint8Array(whole.subarray(0, whole.length - 9)))), "unreadable", "a cut stream");
});

test("the offline vector opens without a key", async () => {
  const url = new URL(vectors.offline.link);
  const link = parseLink(url.pathname, url.hash);
  assert.equal(link.kind, "offline");
  assert.deepEqual(await openOffline(link.deflated), normalizeSnapshot(JSON.parse(vectors.offline.json)));
});

test("an offline link goes through the same ceiling and checks", async () => {
  const bomb = deflateRawSync(Buffer.alloc(60 * 1024 * 1024), { level: 9 });
  assert.equal(await codeOf(openOffline(new Uint8Array(bomb))), "tooLarge");
  assert.equal(await codeOf(openOffline(new Uint8Array(MAX_DEFLATED_BYTES + 1))), "tooLarge");
  assert.equal(await codeOf(openOffline(new Uint8Array(deflateRawSync(Buffer.from('{"v":2}'))))), "newer");
  assert.equal(await codeOf(openOffline(new Uint8Array(deflateRawSync(Buffer.from('{"v":1}'))))), "unreadable");
  assert.equal(await codeOf(openOffline(new Uint8Array([1, 2, 3]))), "unreadable");
});

test("base64url decoding is strict", () => {
  assert.deepEqual(base64urlDecode(""), new Uint8Array(0));
  assert.deepEqual(base64urlDecode("AQID"), new Uint8Array([1, 2, 3]));
  assert.deepEqual(base64urlDecode("_-8"), new Uint8Array([0xff, 0xef]));
  for (const bad of ["A", "AQID=", "AQ+D", "AQ/D", "AQ D", "AQID\n", "ＡＱＩＤ", "AQI\u0000", null, undefined, 5]) {
    assert.equal(base64urlDecode(bad), null, JSON.stringify(bad));
  }
  const bytes = randomBytes(257);
  assert.deepEqual(Buffer.from(base64urlDecode(base64url(bytes))), bytes);
});

test("links that are not whole are told apart from links that are", () => {
  const vector = vectors.seal[0];
  const code = (path, hash) => {
    try {
      return parseLink(path, hash).kind;
    } catch (error) {
      assert.ok(error instanceof ShareError);
      return error.code;
    }
  };
  const good = `#${vector.key}`;
  assert.equal(code(`/s/${vector.id}`, good), "sealed");
  assert.equal(code(`/s/${vector.id}/`, good), "sealed");
  assert.equal(code(`/s/${vector.id}`, `${good}.`), "sealed", "a sentence's full stop");
  assert.equal(code(`/s/${vector.id}`, `${good})`), "sealed");
  assert.equal(code(`/s/${vector.id}`, ""), "incomplete");
  assert.equal(code(`/s/${vector.id}`, "#"), "incomplete");
  assert.equal(code(`/s/${vector.id}`, good.slice(0, -1)), "incomplete");
  assert.equal(code(`/s/${vector.id}`, `${good}A`), "incomplete");
  assert.equal(code(`/s/${vector.id}`, `#${vector.key.replace(/.$/, "+")}`), "incomplete");
  assert.equal(code(`/s/${vector.id.slice(0, 15)}`, good), "incomplete");
  assert.equal(code(`/s/${vector.id}A`, good), "incomplete");
  assert.equal(code(`/s/${vector.id.slice(0, 15)}.`, good), "incomplete");
  assert.equal(code(`/s/${vector.id}/more`, good), "incomplete");
  assert.equal(code("/s/", ""), "incomplete");
  assert.equal(code("/s", ""), "incomplete");
  assert.equal(code("/", good), "incomplete");
  assert.equal(code("/s/", good), "incomplete");
  assert.equal(code("/s/", "#v1:"), "incomplete");
  assert.equal(code("/s/", "#v1:!!!"), "incomplete");
  assert.equal(code("/s/", "#v2:AAAA"), "newer");
  assert.equal(code("/s/", `#v1:${"A".repeat(90000)}`), "tooLarge");
  assert.equal(code("/s/", new URL(vectors.offline.link).hash), "offline");
  assert.equal(code(undefined, undefined), "incomplete");
});

test("a sealed session opens whatever bucket it lands in", async () => {
  for (const noteCount of [0, 40, 300]) {
    const { id, key } = newLink();
    const snapshot = sampleSession();
    snapshot.notes = Array.from({ length: noteCount }, (_, i) => ({
      tSec: i * 60, kind: "observation", text: randomBytes(96).toString("base64"),
    }));
    const wire = seal({ id, key, snapshot });
    const model = await openWire(wire, id, key);
    assert.equal(model.notes.length, noteCount);
  }
});

test("every id in the vectors is the one its manage token creates", () => {
  assert.equal(idFor(Buffer.from(vectors.manage.tokenBase64URL, "base64url")), vectors.manage.id);
  for (const vector of vectors.seal) {
    assert.equal(idFor(Buffer.from(vector.manageTokenBase64URL, "base64url")), vector.id, vector.name);
  }
  assert.equal(vectors.pow.id, vectors.manage.id);
});
