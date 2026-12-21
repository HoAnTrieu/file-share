"use strict";
// rc.5 browser API for E2EE Worker calls, links and fragments.
// API notes:
//   RC5.supported() -> boolean (secure context + Web Crypto + Worker + text/codecs)
//   RC5.worker() -> { call(op, payload = {}, transfers = []) -> Promise, close() }
//   RC5.link(id, secretUint8Array32) -> "/d/<id>#v1.<base64url(32 bytes)>"
//   RC5.parse(fragmentWithOptionalLeadingHash) -> Uint8Array(32); throws on bad input
(function (global) {
  const scriptElement = typeof document !== "undefined" ? document.currentScript : null;
  const SCRIPT_URL = scriptElement && scriptElement.src
    ? scriptElement.src
    : (global.location ? global.location.href : "");

  const B64URL_CHARS = /^[A-Za-z0-9_-]+$/;

  function fail(message) {
    throw new Error(message);
  }

  function encodeB64url(bytes) {
    let binary = "";
    for (let i = 0; i < bytes.length; i++) binary += String.fromCharCode(bytes[i]);
    return global.btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }

  function decodeB64url(token) {
    if (typeof token !== "string" || !B64URL_CHARS.test(token) || token.length % 4 === 1) {
      return null;
    }
    const padded = token.replace(/-/g, "+").replace(/_/g, "/") +
      "=".repeat((4 - (token.length % 4)) % 4);
    let binary;
    try {
      binary = global.atob(padded);
    } catch (e) {
      return null;
    }
    const out = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i);
    // Reject non-canonical trailing bits/forms.
    if (encodeB64url(out) !== token) return null;
    return out;
  }

  function validId(id) {
    if (typeof id !== "string" || id.length !== 22 || !B64URL_CHARS.test(id)) return false;
    const raw = decodeB64url(id);
    return raw !== null && raw.length === 16;
  }

  function supported() {
    try {
      if (global.isSecureContext !== true) return false;
      if (typeof global.Worker !== "function") return false;
      if (typeof global.Promise !== "function") return false;
      if (typeof global.TextEncoder !== "function" ||
          typeof global.TextDecoder !== "function") return false;
      if (typeof global.Uint8Array !== "function" ||
          typeof global.ArrayBuffer !== "function") return false;
      if (typeof global.atob !== "function" || typeof global.btoa !== "function") return false;
      const cryptoObj = global.crypto;
      if (!cryptoObj || typeof cryptoObj.getRandomValues !== "function" ||
          typeof cryptoObj.subtle !== "object" || cryptoObj.subtle === null) return false;
      const subtle = cryptoObj.subtle;
      for (const name of ["importKey", "deriveKey", "encrypt", "decrypt", "digest"]) {
        if (typeof subtle[name] !== "function") return false;
      }
      return true;
    } catch (e) {
      return false;
    }
  }

  function link(id, secret) {
    if (!validId(id)) fail("invalid id");
    if (!(secret instanceof global.Uint8Array) || secret.length !== 32) {
      fail("invalid secret");
    }
    return "/d/" + id + "#v1." + encodeB64url(secret);
  }

  function parse(fragment) {
    if (typeof fragment !== "string") fail("invalid fragment");
    let text = fragment;
    if (text.charAt(0) === "#") text = text.slice(1);
    if (!text.startsWith("v1.")) fail("invalid fragment");
    const token = text.slice(3);
    const secret = decodeB64url(token);
    if (secret === null || secret.length !== 32) fail("invalid fragment");
    return secret;
  }

  function worker() {
    if (typeof global.Worker !== "function") fail("worker unavailable");
    let workerUrl;
    try {
      workerUrl = new URL("rc5_worker.js", SCRIPT_URL || global.location.href);
    } catch (e) {
      fail("worker unavailable");
    }
    let w;
    try {
      w = new global.Worker(workerUrl);
    } catch (e) {
      fail("worker unavailable");
    }

    const pending = new Map();
    let nextId = 1;
    let closed = false;

    w.onmessage = (event) => {
      const message = event.data;
      if (!message || typeof message !== "object") return;
      const entry = pending.get(message.id);
      if (!entry) return;
      pending.delete(message.id);
      if (message.ok === true) {
        entry.resolve(message.result);
      } else {
        const code = typeof message.error === "string" && message.error
          ? message.error
          : "worker_error";
        entry.reject(new Error(code));
      }
    };
    w.onerror = () => {
      const error = new Error("worker error");
      for (const entry of pending.values()) entry.reject(error);
      pending.clear();
    };
    w.onmessageerror = () => {
      const error = new Error("worker error");
      for (const entry of pending.values()) entry.reject(error);
      pending.clear();
    };

    function call(op, payload = {}, transfers = []) {
      return new Promise((resolve, reject) => {
        if (closed) {
          reject(new Error("worker closed"));
          return;
        }
        if (typeof op !== "string" || op.length === 0) {
          reject(new Error("invalid op"));
          return;
        }
        if (!Array.isArray(transfers)) {
          reject(new Error("invalid transfers"));
          return;
        }
        const id = nextId++;
        pending.set(id, { resolve, reject });
        try {
          w.postMessage({ id, op, payload }, transfers);
        } catch (e) {
          pending.delete(id);
          reject(new Error("invalid request"));
        }
      });
    }

    function close() {
      if (closed) return;
      closed = true;
      try { w.terminate(); } catch (e) { /* ignore */ }
      const error = new Error("worker closed");
      for (const entry of pending.values()) entry.reject(error);
      pending.clear();
    }

    return { call, close };
  }

  function showDigest(hex = "") {
    const value = document.getElementById("digestValue");
    const button = document.getElementById("copyDigest");
    document.getElementById("digestPanel").hidden = !hex;
    value.textContent = hex;
    button.onclick = !hex ? null : async () => {
      try {
        await navigator.clipboard.writeText(hex);
        toast("SHA-256 COPIED");
      } catch {
        if (value.textContent !== hex) return;
        document.getSelection().selectAllChildren(value);
        toast("SHA-256 SELECTED · COPY MANUALLY");
      }
    };
  }

  global.RC5 = Object.freeze({ supported, worker, link, parse, showDigest });
})(typeof window !== "undefined" ? window : globalThis);
