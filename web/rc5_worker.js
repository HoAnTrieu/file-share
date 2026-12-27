"use strict";
// rc.5 E2EE Worker: AES-256-GCM records, HKDF-SHA-256, gzip and SHA-256.
// Loads the pinned MIT js-sha256@0.11.1 build (vendor/sha256.min.js).
importScripts("vendor/sha256.min.js");

const VERSION = "e2ee-v1";
const MAX_PART = 4 * 1024 * 1024; // 4 MiB original part
const MAX_BODY = MAX_PART + 64 * 1024 + 29; // server record limit
const MAX_PAYLOAD = MAX_BODY - 29; // 4 MiB + 64 KiB encoded payload
const MAX_PLAINTEXT = MAX_PAYLOAD + 1; // flag byte + encoded payload
const MAX_MANIFEST_BODY = 512 * 1024;
const MAX_SIZE = 10 * 1024 * 1024 * 1024; // 10 GiB original file
const MAX_COUNT = 2560;
const MAX_NAME_UNITS = 255;
const SAMPLE_LEN = 64 * 1024;
const SAMPLE_MAX = SAMPLE_LEN + 4096;

const encoder = new TextEncoder();
const decoder = new TextDecoder("utf-8", { fatal: true });

function fail(code) {
  const error = new Error(code);
  error.rc5 = true;
  return error;
}

function isPlainObject(value) {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function bytesOf(value, code) {
  if (value instanceof ArrayBuffer) return new Uint8Array(value);
  if (ArrayBuffer.isView(value) && value.buffer instanceof ArrayBuffer) {
    return new Uint8Array(value.buffer, value.byteOffset, value.byteLength);
  }
  throw fail(code || "invalid_data");
}

function toHex(bytes) {
  let out = "";
  for (let i = 0; i < bytes.length; i++) {
    out += bytes[i].toString(16).padStart(2, "0");
  }
  return out;
}

async function sha256Hex(bytes) {
  const digest = await crypto.subtle.digest("SHA-256", bytes);
  return toHex(new Uint8Array(digest));
}

function sameHex(a, b) {
  if (typeof a !== "string" || typeof b !== "string" || a.length !== b.length) {
    return false;
  }
  let diff = 0;
  for (let i = 0; i < a.length; i++) diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
  return diff === 0;
}

const HEX64 = /^[0-9a-f]{64}$/;
const B64URL = /^[A-Za-z0-9_-]+$/;

function decodeB64url(text) {
  if (typeof text !== "string" || !B64URL.test(text) || text.length % 4 === 1) {
    throw fail("invalid_id");
  }
  const padded = text.replace(/-/g, "+").replace(/_/g, "/") +
    "=".repeat((4 - (text.length % 4)) % 4);
  let binary;
  try {
    binary = atob(padded);
  } catch (e) {
    throw fail("invalid_id");
  }
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i);
  return out;
}

function encodeB64url(bytes) {
  let binary = "";
  for (let i = 0; i < bytes.length; i++) binary += String.fromCharCode(bytes[i]);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function validId(id) {
  if (typeof id !== "string" || id.length !== 22 || !B64URL.test(id)) return false;
  try {
    const raw = decodeB64url(id);
    return raw.length === 16 && encodeB64url(raw) === id;
  } catch (e) {
    return false;
  }
}

let state = null; // { id, count, partKey, manifestKey }
let hashCtx = null; // independent of init state

function requireState() {
  if (!state) throw fail("uninitialized");
  return state;
}

function aadFor(s, kind, index) {
  return encoder.encode(JSON.stringify([VERSION, s.id, kind, index, s.count]));
}

async function encryptRecord(key, aad, flag, payload) {
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const plain = new Uint8Array(1 + payload.length);
  plain[0] = flag;
  plain.set(payload, 1);
  let cipher;
  try {
    cipher = new Uint8Array(await crypto.subtle.encrypt(
      { name: "AES-GCM", iv, additionalData: aad, tagLength: 128 }, key, plain));
  } catch (e) {
    throw fail("encrypt_failed");
  }
  const body = new Uint8Array(12 + cipher.length);
  body.set(iv, 0);
  body.set(cipher, 12);
  return body;
}

async function readLimited(readable, limit, tooLargeCode) {
  const reader = readable.getReader();
  const chunks = [];
  let total = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      const bytes = value instanceof Uint8Array ? value : new Uint8Array(value);
      total += bytes.byteLength;
      if (total > limit) {
        try { await reader.cancel(); } catch (e) { /* ignore */ }
        throw fail(tooLargeCode);
      }
      chunks.push(bytes);
    }
  } catch (e) {
    if (e && e.rc5) throw e;
    throw fail("stream_failed");
  } finally {
    try { reader.releaseLock(); } catch (e) { /* ignore */ }
  }
  const out = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    out.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return out;
}

async function pumpTransform(bytes, stream, limit, tooLargeCode) {
  const writer = stream.writable.getWriter();
  let writeError = null;
  const writing = (async () => {
    try {
      await writer.write(bytes);
      await writer.close();
    } catch (e) {
      writeError = e;
    }
  })();
  let out;
  try {
    out = await readLimited(stream.readable, limit, tooLargeCode);
  } catch (e) {
    try { await writer.abort(e); } catch (ignored) { /* ignore */ }
    try { await stream.readable.cancel(); } catch (ignored) { /* ignore */ }
    await writing;
    throw e;
  }
  await writing;
  if (writeError) throw fail("stream_failed");
  return out;
}

async function gzipEncode(bytes, limit) {
  if (typeof CompressionStream !== "function") throw fail("gzip_unsupported");
  let stream;
  try {
    stream = new CompressionStream("gzip");
  } catch (e) {
    throw fail("gzip_failed");
  }
  try {
    return await pumpTransform(bytes, stream, limit, "gzip_too_large");
  } catch (e) {
    if (e && e.rc5 && e.message === "gzip_too_large") throw e;
    throw fail("gzip_failed");
  }
}

async function gzipDecode(bytes, limit) {
  if (typeof DecompressionStream !== "function") throw fail("gzip_unsupported");
  let stream;
  try {
    stream = new DecompressionStream("gzip");
  } catch (e) {
    throw fail("invalid_gzip");
  }
  try {
    return await pumpTransform(bytes, stream, limit, "gzip_too_large");
  } catch (e) {
    if (e && e.rc5 && e.message === "gzip_too_large") throw e;
    throw fail("invalid_gzip");
  }
}

// AUTO sampler: 32 regions x 2048 bytes = 64 KiB. Within each 1/32 region the
// offset is a deterministic function of the part index, so parts sample
// different positions instead of always reading the same alignment.
function samplePart(bytes, index) {
  const n = bytes.length;
  const sample = new Uint8Array(SAMPLE_LEN);
  for (let r = 0; r < 32; r++) {
    const start = Math.floor((r * n) / 32);
    const end = Math.floor(((r + 1) * n) / 32);
    const room = end - start - 2048;
    let x = (Math.imul(index, 0x9e3779b1) + Math.imul(r, 0x85ebca6b)) >>> 0;
    x = (x ^ (x >>> 16)) >>> 0;
    x = Math.imul(x, 0x7feb352d) >>> 0;
    x = (x ^ (x >>> 15)) >>> 0;
    x = Math.imul(x, 0x846ca68b) >>> 0;
    x = (x ^ (x >>> 16)) >>> 0;
    const offset = start + (room > 0 ? x % (room + 1) : 0);
    sample.set(bytes.subarray(offset, offset + 2048), r * 2048);
  }
  return sample;
}

function rawChoice(data) {
  return { flag: 0, payload: data, encoding: "raw" };
}

async function encodePart(data, index, mode) {
  if (mode === "off") return rawChoice(data);
  if (typeof CompressionStream !== "function") {
    if (mode === "force") throw fail("gzip_unsupported");
    return rawChoice(data);
  }
  if (mode === "auto" && data.length > SAMPLE_LEN) {
    let sampled;
    try {
      sampled = await gzipEncode(samplePart(data, index), SAMPLE_MAX);
    } catch (e) {
      return rawChoice(data);
    }
    // Keep GZIP only when the 1% sample bar is met.
    if (100 * sampled.length > 99 * SAMPLE_LEN) return rawChoice(data);
  }
  try {
    const compressed = await gzipEncode(data, MAX_PAYLOAD);
    if (mode === "force" || compressed.length < data.length) {
      return { flag: 1, payload: compressed, encoding: "gzip" };
    }
    return rawChoice(data);
  } catch (e) {
    if (mode === "force") {
      throw (e && e.rc5 ? e : fail("gzip_failed"));
    }
    return rawChoice(data);
  }
}

async function opInit(message) {
  if (!isPlainObject(message)) throw fail("invalid_payload");
  const { secret, id, count } = message;
  if (!(secret instanceof Uint8Array) || secret.length !== 32) {
    throw fail("invalid_secret");
  }
  if (!validId(id)) throw fail("invalid_id");
  if (!Number.isInteger(count) || count < 1 || count > MAX_COUNT) {
    throw fail("invalid_count");
  }
  const salt = encoder.encode(id);
  let baseKey;
  try {
    baseKey = await crypto.subtle.importKey("raw", secret, "HKDF", false, ["deriveKey"]);
  } catch (e) {
    throw fail("key_derivation_failed");
  }
  const derive = (info) => crypto.subtle.deriveKey(
    { name: "HKDF", hash: "SHA-256", salt, info: encoder.encode(info) },
    baseKey,
    { name: "AES-GCM", length: 256 },
    false,
    ["encrypt", "decrypt"],
  );
  let partKey;
  let manifestKey;
  try {
    [partKey, manifestKey] = await Promise.all([
      derive("e2ee-v1/part"),
      derive("e2ee-v1/manifest"),
    ]);
  } catch (e) {
    throw fail("key_derivation_failed");
  }
  state = { id, count, partKey, manifestKey };
  return true;
}

async function opSealPart(message) {
  const s = requireState();
  if (!isPlainObject(message)) throw fail("invalid_payload");
  const { index, mode } = message;
  if (!Number.isInteger(index) || index < 1 || index > s.count) {
    throw fail("invalid_index");
  }
  if (mode !== "off" && mode !== "auto" && mode !== "force") {
    throw fail("invalid_mode");
  }
  const data = bytesOf(message.data);
  if (data.length < 1 || data.length > MAX_PART) throw fail("invalid_data_size");
  const { flag, payload: encoded, encoding } = await encodePart(data, index, mode);
  const body = await encryptRecord(s.partKey, aadFor(s, "part", index), flag, encoded);
  if (body.length < 30 || body.length > MAX_BODY) throw fail("body_too_large");
  const sha256 = await sha256Hex(body);
  return { body: body.buffer, sha256, encoding };
}

async function opOpenPart(message) {
  const s = requireState();
  if (!isPlainObject(message)) throw fail("invalid_payload");
  const { index, expected, sha256 } = message;
  if (!Number.isInteger(index) || index < 1 || index > s.count) {
    throw fail("invalid_index");
  }
  if (!Number.isInteger(expected) || expected < 1 || expected > MAX_PART) {
    throw fail("invalid_expected");
  }
  if (typeof sha256 !== "string" || !HEX64.test(sha256)) {
    throw fail("invalid_sha256");
  }
  const body = bytesOf(message.body);
  if (body.length < 30 || body.length > MAX_BODY) throw fail("invalid_body_size");
  const actual = await sha256Hex(body);
  if (!sameHex(actual, sha256)) throw fail("sha256_mismatch");
  const iv = body.subarray(0, 12);
  const cipher = body.subarray(12);
  let plainBuffer;
  try {
    plainBuffer = await crypto.subtle.decrypt(
      { name: "AES-GCM", iv, additionalData: aadFor(s, "part", index), tagLength: 128 },
      s.partKey,
      cipher,
    );
  } catch (e) {
    throw fail("decrypt_failed");
  }
  const plain = new Uint8Array(plainBuffer);
  if (plain.length < 1 || plain.length > MAX_PLAINTEXT) {
    throw fail("invalid_plaintext");
  }
  const flag = plain[0];
  const encoded = plain.subarray(1);
  if (flag === 0) {
    if (encoded.length !== expected) throw fail("part_size_mismatch");
    const out = new Uint8Array(expected);
    out.set(encoded);
    return out.buffer;
  }
  if (flag === 1) {
    if (encoded.length > MAX_PAYLOAD) throw fail("invalid_body_size");
    const decoded = await gzipDecode(encoded, expected);
    if (decoded.length !== expected) throw fail("part_size_mismatch");
    return decoded.buffer;
  }
  throw fail("invalid_flag");
}

function safeName(name) {
  if (typeof name !== "string") throw fail("invalid_manifest");
  if (name.length < 1 || name.length > MAX_NAME_UNITS) throw fail("invalid_manifest");
  if (name === "." || name === "..") throw fail("invalid_manifest");
  if (encoder.encode(name).length > 1024) throw fail("invalid_manifest");
  for (let i = 0; i < name.length; i++) {
    const code = name.charCodeAt(i);
    if (code < 0x20 || code === 0x7f || code === 0x2f || code === 0x5c) {
      throw fail("invalid_manifest");
    }
  }
  return name;
}

function safeMime(mime) {
  if (typeof mime !== "string" || mime.length > 255) throw fail("invalid_manifest");
  for (let i = 0; i < mime.length; i++) {
    const code = mime.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) throw fail("invalid_manifest");
  }
  return mime;
}

function validateManifest(manifest, s) {
  if (!isPlainObject(manifest)) throw fail("invalid_manifest");
  const keys = Object.keys(manifest).sort();
  const wanted = ["count", "id", "mime", "name", "parts", "sha256", "size", "version"];
  if (keys.length !== wanted.length || keys.some((k, i) => k !== wanted[i])) {
    throw fail("invalid_manifest");
  }
  if (manifest.version !== VERSION) throw fail("invalid_manifest");
  if (manifest.id !== s.id) throw fail("invalid_manifest");
  if (manifest.count !== s.count) throw fail("invalid_manifest");
  const size = manifest.size;
  if (!Number.isInteger(size) || size < 1 || size > MAX_SIZE) throw fail("invalid_manifest");
  if (Math.ceil(size / MAX_PART) !== s.count) throw fail("invalid_manifest");
  if (typeof manifest.sha256 !== "string" || !HEX64.test(manifest.sha256)) {
    throw fail("invalid_manifest");
  }
  const name = safeName(manifest.name);
  const mime = safeMime(manifest.mime);
  if (!Array.isArray(manifest.parts) || manifest.parts.length !== s.count) {
    throw fail("invalid_manifest");
  }
  const parts = [];
  for (const part of manifest.parts) {
    if (!isPlainObject(part)) throw fail("invalid_manifest");
    const pkeys = Object.keys(part).sort();
    if (pkeys.length !== 2 || pkeys[0] !== "sha256" || pkeys[1] !== "storedSize") {
      throw fail("invalid_manifest");
    }
    if (!Number.isInteger(part.storedSize) ||
        part.storedSize < 30 || part.storedSize > MAX_BODY) {
      throw fail("invalid_manifest");
    }
    if (typeof part.sha256 !== "string" || !HEX64.test(part.sha256)) {
      throw fail("invalid_manifest");
    }
    parts.push({ storedSize: part.storedSize, sha256: part.sha256 });
  }
  return {
    version: VERSION,
    id: s.id,
    name,
    mime,
    size,
    sha256: manifest.sha256,
    count: s.count,
    parts,
  };
}

async function opSealManifest(message) {
  const s = requireState();
  if (!isPlainObject(message) || !Object.prototype.hasOwnProperty.call(message, "manifest")) {
    throw fail("invalid_payload");
  }
  const manifest = validateManifest(message.manifest, s);
  const raw = encoder.encode(JSON.stringify(manifest));
  if (raw.length < 2 || raw.length > MAX_MANIFEST_BODY - 29) {
    throw fail("manifest_too_large");
  }
  const body = await encryptRecord(s.manifestKey, aadFor(s, "manifest", 0), 0, raw);
  if (body.length < 30 || body.length > MAX_MANIFEST_BODY) {
    throw fail("manifest_too_large");
  }
  return body.buffer;
}

async function opOpenManifest(message) {
  const s = requireState();
  if (!isPlainObject(message)) throw fail("invalid_payload");
  const body = bytesOf(message.body);
  if (body.length < 30 || body.length > MAX_MANIFEST_BODY) {
    throw fail("invalid_body_size");
  }
  const iv = body.subarray(0, 12);
  const cipher = body.subarray(12);
  let plainBuffer;
  try {
    plainBuffer = await crypto.subtle.decrypt(
      { name: "AES-GCM", iv, additionalData: aadFor(s, "manifest", 0), tagLength: 128 },
      s.manifestKey,
      cipher,
    );
  } catch (e) {
    throw fail("decrypt_failed");
  }
  const plain = new Uint8Array(plainBuffer);
  if (plain.length < 2 || plain[0] !== 0) throw fail("invalid_manifest");
  let text;
  try {
    text = decoder.decode(plain.subarray(1));
  } catch (e) {
    throw fail("invalid_manifest");
  }
  let parsed;
  try {
    parsed = JSON.parse(text);
  } catch (e) {
    throw fail("invalid_manifest");
  }
  return validateManifest(parsed, s);
}

function opHashStart() {
  if (!self.sha256 || typeof self.sha256.create !== "function") {
    throw fail("hash_unavailable");
  }
  hashCtx = self.sha256.create();
  return true;
}

function opHashUpdate(message) {
  if (!hashCtx) throw fail("hash_not_started");
  if (!isPlainObject(message)) throw fail("invalid_payload");
  const data = bytesOf(message.data);
  hashCtx.update(data);
  return true;
}

function opHashEnd() {
  if (!hashCtx) throw fail("hash_not_started");
  const hex = hashCtx.hex();
  hashCtx = null;
  if (typeof hex !== "string" || !HEX64.test(hex)) throw fail("hash_failed");
  return hex;
}

const OPS = Object.freeze({
  init: opInit,
  hashStart: opHashStart,
  hashUpdate: opHashUpdate,
  hashEnd: opHashEnd,
  sealPart: opSealPart,
  openPart: opOpenPart,
  sealManifest: opSealManifest,
  openManifest: opOpenManifest,
});

function collectTransfers(value, out) {
  if (value instanceof ArrayBuffer) {
    if (!out.includes(value)) out.push(value);
  } else if (Array.isArray(value)) {
    for (const item of value) collectTransfers(item, out);
  } else if (value && typeof value === "object") {
    for (const key of Object.keys(value)) collectTransfers(value[key], out);
  }
  return out;
}

// Serialize handler execution so hashStart/hashUpdate/hashEnd order is kept
// even if callers fire messages without awaiting each response.
let chain = Promise.resolve();
self.onmessage = (event) => {
  const message = event.data;
  chain = chain.then(async () => {
    const id = message && typeof message === "object" ? message.id : undefined;
    try {
      if (!isPlainObject(message) || typeof message.op !== "string" ||
          !Object.prototype.hasOwnProperty.call(OPS, message.op)) {
        throw fail("unknown_op");
      }
      const result = await OPS[message.op](message.payload);
      const transfers = collectTransfers(result, []);
      self.postMessage({ id, ok: true, result }, transfers);
    } catch (e) {
      const code = e && e.rc5 ? e.message : "worker_error";
      try {
        self.postMessage({ id, ok: false, error: code });
      } catch (ignored) { /* ignore */ }
    }
  });
};
