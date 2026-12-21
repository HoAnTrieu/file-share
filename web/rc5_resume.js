"use strict";
// rc.5 encrypted upload recovery storage and per-upload Web Locks.
// Only encrypted state is written to IndexedDB through a non-extractable
// AES-GCM wrapping key; plaintext names, tokens and keys never enter storage.
(function (global) {
  const DB_NAME = "rc5-e2ee-resume-v1";
  const STORE = "sessions";
  const DB_VERSION = 1;
  const LOCK_PREFIX = "rc5-upload:";
  const encoder = new TextEncoder();
  const decoder = new TextDecoder("utf-8", { fatal: true });
  const localLocks = new Set();

  function fail(message) {
    throw new Error(message);
  }

  function isValidId(id) {
    if (typeof id !== "string" || id.length !== 22 || !/^[A-Za-z0-9_-]+$/.test(id)) {
      return false;
    }
    try {
      const padded = id.replace(/-/g, "+").replace(/_/g, "/") +
        "=".repeat((4 - (id.length % 4)) % 4);
      const binary = global.atob(padded);
      if (binary.length !== 16) return false;
      let back = "";
      for (let i = 0; i < binary.length; i++) back += String.fromCharCode(binary.charCodeAt(i));
      return global.btoa(back).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "") === id;
    } catch (e) {
      return false;
    }
  }

  function available() {
    try {
      if (typeof global.indexedDB !== "object" || global.indexedDB === null) return false;
      if (typeof global.TextEncoder !== "function" || typeof global.TextDecoder !== "function") {
        return false;
      }
      if (typeof global.atob !== "function" || typeof global.btoa !== "function") return false;
      const subtle = global.crypto && global.crypto.subtle;
      if (!subtle || typeof subtle.generateKey !== "function" ||
          typeof subtle.encrypt !== "function" || typeof subtle.decrypt !== "function") {
        return false;
      }
      if (typeof global.crypto.getRandomValues !== "function") return false;
      return true;
    } catch (e) {
      return false;
    }
  }

  function locksAvailable() {
    try {
      return !!(global.navigator && global.navigator.locks &&
        typeof global.navigator.locks.request === "function");
    } catch (e) {
      return false;
    }
  }

  function aadFor(id) {
    return encoder.encode("rc5-resume-v1\0" + id);
  }

  function asBytes(value) {
    if (value instanceof ArrayBuffer) return new Uint8Array(value);
    if (ArrayBuffer.isView(value)) {
      return new Uint8Array(value.buffer, value.byteOffset, value.byteLength);
    }
    fail("session corrupt");
  }

  function openDb() {
    return new Promise((resolve, reject) => {
      if (!available()) {
        reject(new Error("storage unavailable"));
        return;
      }
      let request;
      try {
        request = global.indexedDB.open(DB_NAME, DB_VERSION);
      } catch (e) {
        reject(new Error("storage unavailable"));
        return;
      }
      request.onupgradeneeded = () => {
        const db = request.result;
        if (!db.objectStoreNames.contains(STORE)) {
          db.createObjectStore(STORE, { keyPath: "id" });
        }
      };
      request.onsuccess = () => resolve(request.result);
      request.onerror = () => reject(new Error("storage unavailable"));
      request.onblocked = () => reject(new Error("storage unavailable"));
    });
  }

  function idbRequest(db, mode, action) {
    return new Promise((resolve, reject) => {
      let tx;
      try {
        tx = db.transaction(STORE, mode);
      } catch (e) {
        reject(new Error("storage unavailable"));
        return;
      }
      let result;
      let failed = false;
      const request = action(tx.objectStore(STORE));
      request.onsuccess = () => { result = request.result; };
      request.onerror = () => { failed = true; };
      tx.oncomplete = () => {
        if (failed) reject(new Error("storage unavailable"));
        else resolve(result);
      };
      tx.onerror = () => reject(new Error("storage unavailable"));
      tx.onabort = () => reject(new Error("storage unavailable"));
    });
  }

  function validRecordShape(rec) {
    if (!rec || typeof rec !== "object") return false;
    if (!isValidId(rec.id)) return false;
    if (typeof rec.expiresAt !== "number" || !Number.isFinite(rec.expiresAt)) return false;
    const key = rec.wrap;
    if (!key || typeof key !== "object" || key.extractable !== false) return false;
    if (!key.algorithm || key.algorithm.name !== "AES-GCM") return false;
    if (!Array.isArray(key.usages) || !key.usages.includes("decrypt")) return false;
    let iv;
    try { iv = asBytes(rec.iv); } catch (e) { return false; }
    if (iv.length !== 12) return false;
    let data;
    try { data = asBytes(rec.data); } catch (e) { return false; }
    if (data.length < 30) return false;
    return true;
  }

  async function encryptState(id, state) {
    const key = await global.crypto.subtle.generateKey(
      { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
    const iv = global.crypto.getRandomValues(new Uint8Array(12));
    const plain = encoder.encode(JSON.stringify(state));
    const data = await global.crypto.subtle.encrypt(
      { name: "AES-GCM", iv, additionalData: aadFor(id), tagLength: 128 }, key, plain);
    return { id, expiresAt: state.expiresAt, wrap: key, iv, data };
  }

  async function decryptRecord(rec) {
    if (!validRecordShape(rec)) fail("session corrupt");
    const iv = asBytes(rec.iv);
    const data = asBytes(rec.data);
    let plain;
    try {
      plain = await global.crypto.subtle.decrypt(
        { name: "AES-GCM", iv, additionalData: aadFor(rec.id), tagLength: 128 },
        rec.wrap, data);
    } catch (e) {
      fail("session corrupt");
    }
    let text;
    try {
      text = decoder.decode(new Uint8Array(plain));
    } catch (e) {
      fail("session corrupt");
    }
    let state;
    try {
      state = JSON.parse(text);
    } catch (e) {
      fail("session corrupt");
    }
    if (!state || typeof state !== "object" || state.id !== rec.id || state.v !== 1) {
      fail("session corrupt");
    }
    return { id: rec.id, expiresAt: rec.expiresAt, state };
  }

  async function putSession(id, state) {
    if (!isValidId(id) || !state || typeof state !== "object" ||
        state.id !== id || typeof state.expiresAt !== "number" ||
        !Number.isFinite(state.expiresAt)) {
      fail("invalid session");
    }
    if (!available()) fail("storage unavailable");
    let db;
    try {
      db = await openDb();
      const rec = await encryptState(id, state);
      await idbRequest(db, "readwrite", (store) => store.put(rec));
    } catch (e) {
      if (e && (e.message === "invalid session" || e.message === "storage unavailable")) {
        throw e;
      }
      throw new Error("storage unavailable");
    } finally {
      try { db && db.close(); } catch (e) { /* ignore */ }
    }
  }

  async function loadSession(id) {
    if (!isValidId(id)) fail("invalid session");
    if (!available()) fail("storage unavailable");
    let db;
    try {
      db = await openDb();
      const rec = await idbRequest(db, "readonly", (store) => store.get(id));
      if (!rec) return null;
      const loaded = await decryptRecord(rec);
      return loaded.state;
    } catch (e) {
      if (e && (e.message === "invalid session" || e.message === "session corrupt" ||
          e.message === "storage unavailable")) {
        throw e;
      }
      throw new Error("storage unavailable");
    } finally {
      try { db && db.close(); } catch (e) { /* ignore */ }
    }
  }

  async function deleteSession(id) {
    if (!isValidId(id)) fail("invalid session");
    if (!available()) fail("storage unavailable");
    let db;
    try {
      db = await openDb();
      await idbRequest(db, "readwrite", (store) => store.delete(id));
    } catch (e) {
      throw new Error("storage unavailable");
    } finally {
      try { db && db.close(); } catch (e) { /* ignore */ }
    }
  }

  async function listSessions() {
    if (!available()) fail("storage unavailable");
    let db;
    try {
      db = await openDb();
      const all = await idbRequest(db, "readonly", (store) => store.getAll());
      const nowSec = Math.floor(Date.now() / 1000);
      const out = [];
      const remove = [];
      for (const rec of all || []) {
        if (!validRecordShape(rec) || rec.expiresAt < nowSec) {
          remove.push(rec && rec.id);
          continue;
        }
        try {
          const loaded = await decryptRecord(rec);
          if (loaded.expiresAt < nowSec) remove.push(rec.id);
          else out.push(loaded);
        } catch (e) {
          remove.push(rec && rec.id);
        }
      }
      for (const id of remove) {
        if (isValidId(id)) {
          try {
            await idbRequest(db, "readwrite", (store) => store.delete(id));
          } catch (e) { /* ignore cleanup error */ }
        }
      }
      return out;
    } catch (e) {
      if (e && e.message === "storage unavailable") throw e;
      throw new Error("storage unavailable");
    } finally {
      try { db && db.close(); } catch (e) { /* ignore */ }
    }
  }

  async function pruneExpired(nowMs) {
    if (!available()) return 0;
    const nowSec = Math.floor((typeof nowMs === "number" ? nowMs : Date.now()) / 1000);
    let db;
    try {
      db = await openDb();
      const all = await idbRequest(db, "readonly", (store) => store.getAll());
      let removed = 0;
      for (const rec of all || []) {
        let bad = !validRecordShape(rec) || rec.expiresAt < nowSec;
        if (!bad) {
          try { await decryptRecord(rec); } catch (e) { bad = true; }
        }
        if (bad && rec && isValidId(rec.id)) {
          await idbRequest(db, "readwrite", (store) => store.delete(rec.id));
          removed++;
        }
      }
      return removed;
    } catch (e) {
      return 0;
    } finally {
      try { db && db.close(); } catch (e) { /* ignore */ }
    }
  }

  async function probe() {
    if (!available()) return false;
    let db;
    try {
      db = await openDb();
      return true;
    } catch (e) {
      return false;
    } finally {
      try { db && db.close(); } catch (e) { /* ignore */ }
    }
  }

  async function localLock(id, fn) {
    if (localLocks.has(id)) fail("session busy");
    localLocks.add(id);
    try {
      return await fn();
    } finally {
      localLocks.delete(id);
    }
  }

  function withLock(id, fn) {
    if (!isValidId(id)) return Promise.reject(new Error("invalid session"));
    if (typeof fn !== "function") return Promise.reject(new Error("invalid lock"));
    if (!locksAvailable()) return localLock(id, fn);
    const busy = new Error("session busy");
    try {
      return global.navigator.locks.request(
        LOCK_PREFIX + id, { ifAvailable: true }, async (lock) => {
          if (!lock) throw busy;
          return await fn();
        });
    } catch (e) {
      return Promise.reject(e && e.message === "session busy" ? e : new Error("lock failed"));
    }
  }

  global.RC5Resume = Object.freeze({
    available,
    locksAvailable,
    probe,
    pruneExpired,
    listSessions,
    loadSession,
    putSession,
    deleteSession,
    withLock,
  });
})(typeof window !== "undefined" ? window : globalThis);
