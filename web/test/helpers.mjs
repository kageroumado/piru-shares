// Shared by the unit tests, the browser tests and the test server: the protocol vectors, and a
// sealer that follows docs/protocol/vectors/generate.mjs byte for byte.
import { createCipheriv, createHash, randomBytes } from "node:crypto";
import { deflateRawSync } from "node:zlib";
import { readFileSync } from "node:fs";

export const BUCKETS = [4096, 16384, 65536];
export const AAD_PREFIX = "piru-public-share/1|";

export const vectors = JSON.parse(
  readFileSync(new URL("../../docs/protocol/vectors/public-share-vectors.json", import.meta.url), "utf8"),
);

export const base64url = (bytes) => Buffer.from(bytes).toString("base64url");

/** The first vector's session, parsed: a fresh copy on every call. */
export const sampleSession = () => JSON.parse(vectors.seal[0].json);

/** Seals a frame (already length-prefixed and padded) as a wire blob. */
export function sealFrame({ id, key, nonce = randomBytes(12), frame, version = 0x01 }) {
  const cipher = createCipheriv("aes-256-gcm", key, nonce);
  cipher.setAAD(Buffer.from(AAD_PREFIX + id, "utf8"));
  const sealed = Buffer.concat([cipher.update(frame), cipher.final()]);
  return new Uint8Array(Buffer.concat([Buffer.from([version]), nonce, sealed, cipher.getAuthTag()]));
}

/** Frames deflated bytes into the smallest bucket that holds them. */
export function frameOf(deflated, { length = deflated.length } = {}) {
  const bucket = BUCKETS.find((size) => 4 + deflated.length <= size);
  if (!bucket) throw new Error("too large for any bucket");
  const frame = Buffer.alloc(bucket);
  frame.writeUInt32BE(length, 0);
  Buffer.from(deflated).copy(frame, 4);
  return frame;
}

/** Seals a snapshot (an object, or the JSON text itself) the way the app does. */
export function seal({ id, key, nonce, snapshot }) {
  const json = typeof snapshot === "string" ? snapshot : JSON.stringify(snapshot);
  const deflated = deflateRawSync(Buffer.from(json, "utf8"), { level: 9 });
  return sealFrame({ id, key, nonce, frame: frameOf(deflated) });
}

/** The id a manage token creates: the first 12 bytes of SHA-256("piru-public-share/1|id|" ‖ token). */
export const idFor = (token) => base64url(createHash("sha256").update("piru-public-share/1|id|", "utf8").update(token).digest().subarray(0, 12));

/** A fresh manage token, the id it creates and a key, with the link path and fragment that open them. */
export function newLink() {
  const token = randomBytes(32);
  const id = idFor(token);
  const key = randomBytes(32);
  return { id, key, token, path: `/s/${id}`, fragment: base64url(key), href: `/s/${id}#${base64url(key)}` };
}

/** The fragment of an offline link for a snapshot. */
export function offlineFragment(snapshot) {
  const json = typeof snapshot === "string" ? snapshot : JSON.stringify(snapshot);
  return `v1:${deflateRawSync(Buffer.from(json, "utf8"), { level: 9 }).toString("base64url")}`;
}
