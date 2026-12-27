"use strict";
const $ = (id) => document.getElementById(id);
const toast = (msg) => {
  const t = $("toast");
  if (!t) return;
  t.textContent = msg;
  t.style.display = "block";
  clearTimeout(toast._t);
  toast._t = setTimeout(() => { t.style.display = "none"; }, 2000);
};

// Theme
// Background is fixed near-black; only accents change (see theme.js).

// Matrix rain
const c = document.getElementById("rain");
const ctx = c.getContext("2d");
const chars = "01アイウエオカキクケコサシスセソタチツテトナニヌネノ";
let cols, drops;
function resizeRain() { c.width = innerWidth; c.height = innerHeight; cols = Math.floor(c.width / 16); drops = Array(cols).fill(1); }
resizeRain(); addEventListener("resize", resizeRain);
function drawRain() {
  ctx.fillStyle = "rgba(5,10,5,0.08)"; ctx.fillRect(0, 0, c.width, c.height);
  ctx.fillStyle = "#39ff14"; ctx.font = "14px monospace";
  for (let i = 0; i < drops.length; i++) {
    const ch = chars[Math.floor(Math.random() * chars.length)];
    ctx.fillText(ch, i * 16, drops[i] * 16);
    if (drops[i] * 16 > c.height && Math.random() > 0.975) drops[i] = 0;
    drops[i]++;
  }
  if (!matchMedia("(prefers-reduced-motion: reduce)").matches) requestAnimationFrame(drawRain);
}
drawRain();

// ---------------------------------------------------------------------------
// rc.5 encrypted upload constants and errors
// ---------------------------------------------------------------------------
const VERSION = "e2ee-v1";
const PART_SIZE = 4 * 1024 * 1024;
const MAX_PARTS = 2560;
const MAX_FILE = 10 * 1024 * 1024 * 1024;
const MIN_RECORD = 30;
const MAX_RECORD = PART_SIZE + 65536 + 29;
const MAX_MANIFEST = 512 * 1024;
const HASH_CHUNK = 1024 * 1024;
const SEAL_POOL_SIZE = 3;
const PUT_CONCURRENCY = 3;
// Leave time for a stalled reader (35s) and an expired queue lease (60s).
// These are delays between transient failures, independent of queue polling.
const RETRY_DELAYS_MS = [1000, 2000, 4000, 8000, 16000, 16000, 16000, 16000];
const XHR_TIMEOUT_MS = 45000;
const encoder = new TextEncoder();

const MSG_CANCELLED = "CANCELLED";
const MSG_EXPIRED = "UPLOAD EXPIRED - START A NEW UPLOAD";
const MSG_VERIFY = "CANNOT VERIFY UPLOAD - START A NEW UPLOAD";
const MSG_SOURCE_CHANGED = "SOURCE CHANGED - START A NEW UPLOAD";
const MSG_BUSY = "THIS UPLOAD IS ALREADY OPEN IN ANOTHER TAB";
const MSG_TRANSIENT = "UPLOAD FAILED - KEEP THIS TAB OPEN OR RELOAD TO RESUME";
const MSG_COMPLETE_TRANSIENT = "COMPLETE FAILED - KEEP THIS TAB OPEN OR RELOAD TO RESUME";
const MSG_ENCRYPTION = "ENCRYPTION FAILED - START A NEW UPLOAD";
const MSG_SECURITY = "HTTPS REQUIRED — OPEN THIS PAGE OVER HTTPS OR ON LOCALHOST. PLAIN HTTP ON THE LOCAL NETWORK CANNOT SEND OR RECEIVE FILES. ENCRYPTED UPLOAD IS BLOCKED.";
const MSG_SUPPORT = "ENCRYPTION UNAVAILABLE — WEB CRYPTO OR WORKER CAPABILITIES ARE MISSING. UPLOAD IS BLOCKED TO PROTECT YOUR FILE.";
const MSG_RECOVERY = "RECOVERY UNAVAILABLE — SECURE STORAGE OR WEB LOCKS MISSING. KEEP THIS TAB OPEN; ONLY RETRY IN THIS TAB.";
const MSG_RECOVERY_LOST = "RECOVERY LOST — KEEP THIS TAB OPEN; ONLY RETRY IN THIS TAB.";

class UploadError extends Error {
  constructor(kind, message) {
    super(message);
    this.name = "UploadError";
    this.kind = kind;
  }
}

// ---------------------------------------------------------------------------
// UI state (one active upload per tab)
// ---------------------------------------------------------------------------
let selectedFile = null;
let activeRun = null;
let uploadPolicy = null;
let policyError = null;
let expiryDays = 7;
let expiryHours = null;
let queueCtl = null;
let queueWaitReject = null;
let capabilityWarningKind = null;

// ---------------------------------------------------------------------------
// Security context, origin and capability warnings
// ---------------------------------------------------------------------------
function isLoopbackHost(host) {
  if (host === "localhost" || host === "::1" || host === "[::1]") return true;
  return /^127\.(?:(?:25[0-5])|(?:2[0-4][0-9])|(?:1?[0-9]?[0-9]))\.(?:(?:25[0-5])|(?:2[0-4][0-9])|(?:1?[0-9]?[0-9]))\.(?:(?:25[0-5])|(?:2[0-4][0-9])|(?:1?[0-9]?[0-9]))$/.test(host);
}

function securityStatus() {
  let secure = false, proto = "", host = "", origin = "";
  try {
    secure = window.isSecureContext === true;
    proto = window.location.protocol;
    host = window.location.hostname;
    origin = window.location.origin;
  } catch (e) { /* treated as untrusted */ }
  const originOk = secure && !!origin && origin !== "null" && (
    (proto === "https:" && !!host) ||
    (proto === "http:" && isLoopbackHost(host))
  );
  let supported = false;
  try {
    supported = originOk && !!(window.RC5 && typeof window.RC5.supported === "function" &&
      window.RC5.supported());
  } catch (e) { supported = false; }
  if (!originOk) {
    return { ok: false, message: MSG_SECURITY };
  }
  if (!supported) {
    return { ok: false, message: MSG_SUPPORT };
  }
  return { ok: true, origin };
}

function trustedOrigin() {
  const st = securityStatus();
  return st.ok ? st.origin : null;
}

function setCapabilityWarning(kind, text) {
  const el = $("capabilityWarning");
  capabilityWarningKind = text ? kind : null;
  if (!el) return;
  el.textContent = text || "";
  el.style.display = text ? "block" : "none";
}

function showSecurityWarning(status) {
  setCapabilityWarning("security", status.message);
  $("uploadBtn").disabled = true;
}

function showPolicyWarning(message) {
  if (capabilityWarningKind === "security") return;
  setCapabilityWarning("policy", message);
  $("uploadBtn").disabled = true;
}

function clearPolicyWarning() {
  if (capabilityWarningKind === "policy") {
    setCapabilityWarning(null, "");
  }
}

function showRecoveryWarning(lost) {
  if (capabilityWarningKind === "security") return;
  setCapabilityWarning(lost ? "recovery_lost" : "recovery",
    lost ? MSG_RECOVERY_LOST : MSG_RECOVERY);
}

function clearRecoveryWarningIfOnly() {
  if (capabilityWarningKind === "recovery" || capabilityWarningKind === "recovery_lost") {
    setCapabilityWarning(null, "");
  }
}

function checkAbort(signal) {
  if (signal && signal.aborted) throw abortError(signal);
}

function abortError(signal) {
  const reason = signal && signal.reason;
  if (reason instanceof UploadError) return reason;
  return new UploadError("cancelled", MSG_CANCELLED);
}

function normalizeError(err, signal) {
  if (err instanceof UploadError) return err;
  if (signal && signal.aborted) {
    const reason = signal.reason;
    return reason instanceof UploadError ? reason : new UploadError("cancelled", MSG_CANCELLED);
  }
  const text = err && typeof err.message === "string" ? err.message : "";
  if (text === "session busy") return new UploadError("busy", MSG_BUSY);
  if (text === "session corrupt" || text === "invalid session") {
    return new UploadError("verify", MSG_VERIFY);
  }
  if (text === "storage unavailable") {
    return new UploadError("transient", "STORAGE ERROR - KEEP THIS TAB OPEN OR RELOAD TO RESUME");
  }
  if (text === "worker closed") {
    return new UploadError("encryption", MSG_ENCRYPTION);
  }
  if (text.indexOf("gzip") >= 0) {
    return new UploadError("encryption", "GZIP COMPRESSION UNAVAILABLE - UPLOAD STOPPED");
  }
  if (text.indexOf("invalid_") === 0 || text.indexOf("_failed") >= 0 ||
      text === "uninitialized" || text === "body_too_large" || text === "worker_error") {
    return new UploadError("encryption", MSG_ENCRYPTION);
  }
  return new UploadError("transient", MSG_TRANSIENT);
}

// ---------------------------------------------------------------------------
// File metadata and encoding helpers
// ---------------------------------------------------------------------------
function bytesToB64url(bytes) {
  let binary = "";
  const step = 0x8000;
  for (let i = 0; i < bytes.length; i += step) {
    binary += String.fromCharCode(...bytes.subarray(i, i + step));
  }
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function decodeB64urlStrict(text) {
  if (typeof text !== "string" || !/^[A-Za-z0-9_-]+$/.test(text) || text.length % 4 === 1) {
    throw new Error("session corrupt");
  }
  const padded = text.replace(/-/g, "+").replace(/_/g, "/") +
    "=".repeat((4 - (text.length % 4)) % 4);
  let binary;
  try { binary = atob(padded); } catch (e) { throw new Error("session corrupt"); }
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i);
  if (bytesToB64url(out) !== text) throw new Error("session corrupt");
  return out;
}

function isCanonicalB64url(value, byteLength) {
  if (typeof value !== "string") return false;
  try {
    const bytes = decodeB64urlStrict(value);
    return bytes.length === byteLength;
  } catch (e) { return false; }
}

function isCanonicalId(value) { return isCanonicalB64url(value, 16); }
function isWriteToken(value) { return isCanonicalB64url(value, 32); }

function isPlainObject(value) {
  return !!value && typeof value === "object" && !Array.isArray(value);
}

function isHex64(value) {
  return typeof value === "string" && /^[0-9a-f]{64}$/.test(value);
}

function isSafeName(name) {
  if (typeof name !== "string" || name.length < 1 || name.length > 255) return false;
  if (name === "." || name === "..") return false;
  let bytes;
  try { bytes = encoder.encode(name).length; } catch (e) { return false; }
  if (bytes > 1024) return false;
  for (let i = 0; i < name.length; i++) {
    const code = name.charCodeAt(i);
    if (code < 0x20 || code === 0x7f || code === 0x2f || code === 0x5c) return false;
  }
  return true;
}

function validateFileMeta(f) {
  if (!f || typeof f !== "object" || typeof f.name !== "string") {
    throw new UploadError("file", "FILE NOT SUPPORTED");
  }
  if (!Number.isFinite(f.size) || f.size < 1) {
    throw new UploadError("file", "FILE EMPTY - NOT SUPPORTED");
  }
  const maxFileBytes = uploadPolicy ? uploadPolicy.maxFileBytes : MAX_FILE;
  const maxParts = uploadPolicy ? uploadPolicy.maxParts : MAX_PARTS;
  if (f.size > maxFileBytes) {
    throw new UploadError("file", `FILE TOO LARGE (>${formatLimitLabel(maxFileBytes, uploadPolicy ? uploadPolicy.mode : "days")})`);
  }
  const count = Math.ceil(f.size / PART_SIZE);
  if (count < 1 || count > maxParts) {
    throw new UploadError("file", `TOO MANY PARTS (MAX ${maxParts})`);
  }
  if (!isSafeName(f.name)) {
    throw new UploadError("file", "UNSUPPORTED FILE NAME");
  }
  let mime = typeof f.type === "string" ? f.type : "";
  if (!mime) mime = "application/octet-stream";
  if (mime.length > 255 || /[\u0000-\u001f\u007f]/.test(mime)) {
    throw new UploadError("file", "UNSUPPORTED FILE TYPE");
  }
  const lastModified = Number.isFinite(f.lastModified) ? f.lastModified : 0;
  return { name: f.name, mime, size: f.size, lastModified, count };
}

function partRangeFor(n, state) {
  const start = (n - 1) * state.chunkSize;
  const end = Math.min(start + state.chunkSize, state.size);
  return { start, end, length: end - start };
}

function isExpiredNow(expiresAt) {
  return Math.floor(Date.now() / 1000) > expiresAt;
}

function formatBytes(n) {
  if (n < 1024) return n + " B";
  const u = ["KB", "MB", "GB", "TB"]; let i = -1;
  do { n /= 1024; i++; } while (n >= 1024 && i < u.length - 1);
  return n.toFixed(1) + " " + u[i];
}

// Clipboard works on HTTPS/localhost via navigator.clipboard, and on plain
// LAN HTTP via the legacy execCommand fallback.
async function copyText(text) {
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch (e) { /* fallback below */ }
  try {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.left = "-9999px";
    ta.style.top = "0";
    document.body.appendChild(ta);
    ta.focus();
    ta.select();
    const ok = document.execCommand("copy");
    ta.remove();
    return ok;
  } catch (e) {
    return false;
  }
}

// ---------------------------------------------------------------------------
// Queue UI and ticket helpers
// ---------------------------------------------------------------------------
function hideQueuePanel() {
  const p = $("queuePanel");
  if (p) p.style.display = "none";
  if (window.QueueUI) {
    QueueUI.restoreTitle();
    if (QueueUI.refreshLaneStatus) QueueUI.refreshLaneStatus();
  }
}

function showQueuePanel(rank, waiting, eta) {
  $("queuePanel").style.display = "block";
  $("queueRank").textContent = `QUEUE: you are #${rank} of ${Math.max(rank, waiting || 1)}`;
  $("queueEta").textContent = "estimate: " + (window.QueueUI ? QueueUI.fmtEta(eta) : "-");
  if (window.QueueUI) {
    QueueUI.setRank(rank);
    if (QueueUI.refreshLaneStatus) QueueUI.refreshLaneStatus();
  }
  const p = $("queuePanel");
  p.classList.remove("rank-pop");
  void p.offsetWidth;
  p.classList.add("rank-pop");
}

function stopQueuePoll(err) {
  const reject = queueWaitReject;
  queueWaitReject = null;
  if (queueCtl) {
    try { queueCtl.stop(); } catch (e) { /* ignore */ }
    queueCtl = null;
  }
  hideQueuePanel();
  if (reject && err) {
    try { reject(err); } catch (e) { /* ignore */ }
  }
}

function waitForQueueTurn(run, ticketId) {
  return new Promise((resolve, reject) => {
    let settled = false;
    let lastRank = 0;
    const cleanup = () => {
      if (queueCtl) {
        try { queueCtl.stop(); } catch (e) { /* ignore */ }
        queueCtl = null;
      }
      queueWaitReject = null;
      run.signal.removeEventListener("abort", onAbort);
    };
    const finish = (err) => {
      if (settled) return;
      settled = true;
      cleanup();
      if (err) { hideQueuePanel(); reject(err); }
      else { hideQueuePanel(); resolve(); }
    };
    const onAbort = () => finish(abortError(run.signal));
    queueWaitReject = finish;
    showQueuePanel(1, 1, null);
    if (run.signal.aborted) {
      finish(abortError(run.signal));
      return;
    }
    run.signal.addEventListener("abort", onAbort, { once: true });
    queueCtl = QueueUI.poll(ticketId, {
      onStatus(st) {
        if (settled || !st || typeof st !== "object") return;
        if (st.state === "active") {
          toast("YOUR TURN - starting");
          if (QueueUI.beepOnTurn) QueueUI.beepOnTurn();
          finish(null);
          return;
        }
        if (st.state === "waiting") {
          const waiting = Number.isInteger(st.waiting) ? st.waiting : 0;
          const active = Number.isInteger(st.active) ? st.active : 0;
          const rank = Number.isInteger(st.position) && st.position > 0 ? st.position : 1;
          $("queueRank").textContent = `QUEUE: you are #${rank} of ${Math.max(rank, waiting + active)}`;
          $("queueEta").textContent = "estimate: " + QueueUI.fmtEta(st.etaSeconds);
          $("queueMsg").textContent = "Another transfer is running. You start automatically. Keep this tab open.";
          QueueUI.setRank(rank);
          if (rank !== lastRank) {
            lastRank = rank;
            const p = $("queuePanel");
            p.classList.remove("rank-pop");
            void p.offsetWidth;
            p.classList.add("rank-pop");
          }
        }
      },
      onError() {
        if (!settled) $("queueMsg").textContent = "reconnecting... keep this tab open.";
      },
      onExpired() {
        if (!settled) finish(new UploadError("queue_expired", "QUEUE TICKET EXPIRED - REJOINING"));
      },
    });
  });
}

function validateQueue(queue) {
  if (!isPlainObject(queue) ||
      (queue.state !== "active" && queue.state !== "waiting") ||
      !isCanonicalId(queue.ticketId)) {
    throw new UploadError("request", "QUEUE RESPONSE INVALID");
  }
  return queue;
}

async function updateTicket(ctx, ticketId) {
  if (!isCanonicalId(ticketId)) throw new UploadError("request", "QUEUE RESPONSE INVALID");
  if (ctx.ticket === ticketId && ctx.state.ticket === ticketId && ctx.run.ticket === ticketId) {
    return;
  }
  ctx.ticket = ticketId;
  ctx.state.ticket = ticketId;
  ctx.run.ticket = ticketId;
  await persistState(ctx);
}

async function refreshStatus(ctx, signal = ctx.run.signal) {
  const state = ctx.state;
  let res;
  for (let attempt = 1; ; attempt++) {
    checkAbort(signal);
    if (state.v !== 2 && isExpiredNow(state.expiresAt)) throw new UploadError("expired", MSG_EXPIRED);
    try {
      res = await requestJSON(signal, "GET", `/api/uploads/${encodeURIComponent(state.id)}`,
        { headers: { "X-Write-Token": state.writeToken } }, 15000);
    } catch (err) {
      if (err.kind !== "transient") throw err;
      res = null;
    }
    const delay = retryDelay(res, attempt);
    if (!delay) break;
    await sleep(delay, signal);
  }
  if (!res) throw new UploadError("transient", MSG_TRANSIENT);
  if (res.status === 404 || res.status === 410) {
    throw new UploadError("expired", MSG_EXPIRED);
  }
  if (res.status === 403) throw new UploadError("verify", MSG_VERIFY);
  if (res.status === 503) throw new UploadError("transient", "QUEUE FULL - TRY AGAIN LATER");
  if (res.status === 429) throw new UploadError("transient", "RATE LIMITED - TRY AGAIN LATER");
  if (!res.ok || !isPlainObject(res.data)) {
    throw new UploadError("transient", "COULD NOT READ UPLOAD STATUS");
  }
  return validateStatusData(ctx, res.data);
}

async function ensureQueueReady(ctx, queue) {
  let q = validateQueue(queue);
  let reacquires = 0;
  for (;;) {
    await updateTicket(ctx, q.ticketId);
    if (q.state === "active") return;
    try {
      await waitForQueueTurn(ctx.run, q.ticketId);
      return;
    } catch (err) {
      const e = normalizeError(err, ctx.run.signal);
      if (e.kind === "queue_expired" && reacquires < 3) {
        reacquires++;
        const status = await refreshStatus(ctx);
        if (status.status !== "uploading" || !status.queue) {
          throw new UploadError("verify", MSG_VERIFY);
        }
        q = validateQueue(status.queue);
        continue;
      }
      throw e;
    }
  }
}

// ---------------------------------------------------------------------------
// Network helpers
// ---------------------------------------------------------------------------
async function requestJSON(signal, method, url, options = {}, timeoutMs = 15000) {
  const ctl = new AbortController();
  const timer = setTimeout(() => ctl.abort(), timeoutMs);
  const onAbort = () => ctl.abort(signal.reason);
  if (signal) {
    if (signal.aborted) ctl.abort(signal.reason);
    else signal.addEventListener("abort", onAbort, { once: true });
  }
  try {
    const res = await fetch(url, {
      method,
      headers: options.headers || {},
      body: options.body,
      cache: "no-store",
      signal: ctl.signal,
    });
    let text = "";
    try {
      text = await res.text();
    } catch (e) {
      if (signal && signal.aborted) throw abortError(signal);
      throw new UploadError("transient", "NETWORK ERROR");
    }
    let data = null;
    try { data = text ? JSON.parse(text) : null; } catch (e) { data = null; }
    return { status: res.status, ok: res.ok, data, text };
  } catch (e) {
    if (e instanceof UploadError) throw e;
    if (signal && signal.aborted) throw abortError(signal);
    if (ctl.signal.aborted) throw new UploadError("transient", "REQUEST TIMED OUT");
    throw new UploadError("transient", "NETWORK ERROR");
  } finally {
    clearTimeout(timer);
    if (signal) signal.removeEventListener("abort", onAbort);
  }
}

function sendXHR(signal, url, headers, body, onProgress) {
  return new Promise((resolve, reject) => {
    if (signal.aborted) { reject(abortError(signal)); return; }
    const xhr = new XMLHttpRequest();
    xhr.open("PUT", url, true);
    for (const [key, value] of Object.entries(headers)) xhr.setRequestHeader(key, value);
    let timer = null;
    let settled = false;
    const cleanup = () => {
      if (timer) { clearTimeout(timer); timer = null; }
      signal.removeEventListener("abort", onAbort);
      xhr.onload = xhr.onerror = xhr.onabort = xhr.ontimeout = null;
      xhr.upload.onprogress = null;
    };
    const done = (err, res) => {
      if (settled) return;
      settled = true;
      cleanup();
      if (err) reject(err); else resolve(res);
    };
    const failAndAbort = (err) => {
      if (settled) return;
      settled = true;
      cleanup();
      try { xhr.abort(); } catch (e) { /* ignore */ }
      reject(err);
    };
    const onAbort = () => failAndAbort(abortError(signal));
    const refresh = () => {
      if (timer) clearTimeout(timer);
      timer = setTimeout(() => failAndAbort(new UploadError("transient", "PART UPLOAD TIMED OUT")),
        XHR_TIMEOUT_MS);
    };
    xhr.upload.onprogress = (event) => {
      refresh();
      if (onProgress && event.lengthComputable && body.byteLength) {
        onProgress(Math.min(1, event.loaded / body.byteLength));
      }
    };
    xhr.onload = () => done(null, { status: xhr.status, text: xhr.responseText || "" });
    xhr.onerror = () => done(new UploadError("transient", "NETWORK ERROR"));
    xhr.onabort = () => done(signal.aborted ? abortError(signal) :
      new UploadError("transient", "REQUEST ABORTED"));
    xhr.ontimeout = () => done(new UploadError("transient", "PART UPLOAD TIMED OUT"));
    signal.addEventListener("abort", onAbort, { once: true });
    refresh();
    try {
      xhr.send(body);
    } catch (e) {
      done(new UploadError("transient", "REQUEST FAILED"));
    }
  });
}

async function cancelServerUpload(id, token) {
  if (!isCanonicalId(id) || !isWriteToken(token)) return;
  try {
    const ctl = new AbortController();
    const timer = setTimeout(() => ctl.abort(), 5000);
    try {
      await fetch(`/api/uploads/${encodeURIComponent(id)}`, {
        method: "DELETE",
        headers: { "X-Write-Token": token },
        cache: "no-store",
        keepalive: true,
        signal: ctl.signal,
      });
    } finally {
      clearTimeout(timer);
    }
  } catch (e) { /* best effort server cleanup */ }
}

function retryDelay(result, attempt) {
  const status = result?.status ?? 0;
  if (status === 507) throw new UploadError("transient", "INSUFFICIENT STORAGE");
  if (status === 0 || status === 408 || status === 429 || (status >= 500 && status < 600)) {
    return RETRY_DELAYS_MS[attempt - 1] || 0;
  }
  return 0;
}

function sleep(ms, signal) {
  return new Promise((resolve, reject) => {
    if (signal && signal.aborted) { reject(abortError(signal)); return; }
    const timer = setTimeout(() => {
      if (signal) signal.removeEventListener("abort", onAbort);
      resolve();
    }, ms);
    const onAbort = () => {
      clearTimeout(timer);
      signal.removeEventListener("abort", onAbort);
      reject(abortError(signal));
    };
    if (signal) signal.addEventListener("abort", onAbort, { once: true });
  });
}

function isTicketConflict(text) {
  try {
    const code = JSON.parse(text)?.error?.code;
    return code === "upload_ticket_expired" || code === "upload_waiting";
  } catch (e) {
    return false;
  }
}

// ---------------------------------------------------------------------------
// Session state persistence (encrypted by RC5Resume)
// ---------------------------------------------------------------------------
function serializeState(state) {
  const parts = {};
  for (const key of Object.keys(state.parts)) {
    const p = state.parts[key];
    parts[key] = { storedSize: p.storedSize, sha256: p.sha256, encoding: p.encoding };
  }
  const out = {
    v: state.v,
    id: state.id,
    secret: bytesToB64url(state.secret),
    writeToken: state.writeToken,
    chunkSize: state.chunkSize,
    totalParts: state.totalParts,
    compressionMode: state.compressionMode,
    expiresAt: state.expiresAt,
    name: state.name,
    mime: state.mime,
    size: state.size,
    lastModified: state.lastModified,
    originalSha256: state.originalSha256,
    createdAt: state.createdAt,
    parts,
    manifest: state.manifest ? bytesToB64url(state.manifest) : null,
    ticket: state.ticket,
  };
  if (state.v === 2) out.expiryHours = state.expiryHours;
  else out.expiryDays = state.expiryDays;
  return out;
}

function validateStoredPart(value, totalParts) {
  if (!isPlainObject(value)) throw new Error("session corrupt");
  const keys = Object.keys(value).sort();
  if (keys.length !== 3 || keys[0] !== "encoding" || keys[1] !== "sha256" ||
      keys[2] !== "storedSize") {
    throw new Error("session corrupt");
  }
  if (!Number.isInteger(value.storedSize) || value.storedSize < MIN_RECORD ||
      value.storedSize > MAX_RECORD) {
    throw new Error("session corrupt");
  }
  if (!isHex64(value.sha256)) throw new Error("session corrupt");
  if (value.encoding !== "raw" && value.encoding !== "gzip") {
    throw new Error("session corrupt");
  }
  return { storedSize: value.storedSize, sha256: value.sha256, encoding: value.encoding };
}

function runtimeStateFromLoaded(raw) {
  const isV1 = isPlainObject(raw) && raw.v === 1 && Number.isInteger(raw.expiryDays) && raw.expiryDays > 0;
  const isV2 = isPlainObject(raw) && raw.v === 2 && Number.isInteger(raw.expiryHours) && raw.expiryHours > 0;
  if ((!isV1 && !isV2) || !isCanonicalId(raw.id) ||
      !isWriteToken(raw.writeToken) || raw.chunkSize !== PART_SIZE ||
      !Number.isInteger(raw.totalParts) || raw.totalParts < 1 || raw.totalParts > MAX_PARTS ||
      !["off", "auto", "force"].includes(raw.compressionMode) ||
      !Number.isInteger(raw.expiresAt) || raw.expiresAt <= 0 ||
      !isSafeName(raw.name) ||
      typeof raw.mime !== "string" || raw.mime.length > 255 ||
      /[\u0000-\u001f\u007f]/.test(raw.mime) ||
      !Number.isSafeInteger(raw.size) || raw.size < 1 || raw.size > MAX_FILE ||
      !Number.isFinite(raw.lastModified) || !isHex64(raw.originalSha256) ||
      !Number.isFinite(raw.createdAt) || !isCanonicalId(raw.ticket) ||
      !isPlainObject(raw.parts) || Math.ceil(raw.size / PART_SIZE) !== raw.totalParts) {
    throw new Error("session corrupt");
  }
  const secret = decodeB64urlStrict(raw.secret);
  if (secret.length !== 32) throw new Error("session corrupt");
  let manifest = null;
  if (raw.manifest !== null) {
    manifest = decodeB64urlStrict(raw.manifest);
    if (manifest.length < MIN_RECORD || manifest.length > MAX_MANIFEST) {
      throw new Error("session corrupt");
    }
  }
  const parts = {};
  for (const key of Object.keys(raw.parts)) {
    if (!/^[1-9][0-9]*$/.test(key)) throw new Error("session corrupt");
    const n = Number(key);
    if (!Number.isInteger(n) || n < 1 || n > raw.totalParts) throw new Error("session corrupt");
    parts[key] = validateStoredPart(raw.parts[key], raw.totalParts);
  }
  const out = {
    v: raw.v,
    id: raw.id,
    secret,
    writeToken: raw.writeToken,
    chunkSize: raw.chunkSize,
    totalParts: raw.totalParts,
    compressionMode: raw.compressionMode,
    expiresAt: raw.expiresAt,
    name: raw.name,
    mime: raw.mime,
    size: raw.size,
    lastModified: raw.lastModified,
    originalSha256: raw.originalSha256,
    createdAt: raw.createdAt,
    parts,
    manifest,
    ticket: raw.ticket,
  };
  if (raw.v === 2) out.expiryHours = raw.expiryHours;
  else out.expiryDays = raw.expiryDays;
  return out;
}

function isRecoveryPolicyCompatible(state) {
  if (!uploadPolicy || !state) return false;
  if (state.size > uploadPolicy.maxFileBytes || state.totalParts > uploadPolicy.maxParts) return false;
  if (uploadPolicy.mode === "hours") {
    return state.v === 2 && uploadPolicy.choices.includes(state.expiryHours);
  }
  return state.v === 1 && uploadPolicy.choices.includes(state.expiryDays);
}

function isMatchingState(state, meta, originalSha256) {
  return !!state && state.name === meta.name && state.mime === meta.mime &&
    state.size === meta.size && state.originalSha256 === originalSha256 &&
    state.chunkSize === PART_SIZE && state.totalParts === meta.count;
}

function pickSession(candidates) {
  candidates.sort((a, b) => {
    const at = typeof a.state.createdAt === "number" ? a.state.createdAt : 0;
    const bt = typeof b.state.createdAt === "number" ? b.state.createdAt : 0;
    if (bt !== at) return bt - at;
    return (b.expiresAt || 0) - (a.expiresAt || 0);
  });
  return candidates[0];
}

function makeContext(run, state, file, hashWorker, resumed) {
  return {
    run,
    id: state.id,
    state,
    file,
    hashWorker,
    ticket: state.ticket,
    committed: new Map(),
    resumed: !!resumed,
    doneSet: new Set(),
    pending: new Map(),
    persistChain: Promise.resolve(),
    sealPool: null,
    retries: 0,
    phase: "UPLOADING",
    serverCompleted: false,
    startTime: 0,
    lastRender: 0,
  };
}

async function deleteLocalRecovery(id) {
  if (!window.RC5Resume || !RC5Resume.available()) return;
  try { await RC5Resume.deleteSession(id); } catch (e) { /* best effort */ }
}

async function failRecoveryWrite(ctx) {
  ctx.run.recoveryEnabled = false;
  showRecoveryWarning(true);
  toast("RECOVERY LOST - KEEP THIS TAB OPEN");
  await deleteLocalRecovery(ctx.state.id);
}

function persistState(ctx) {
  if (!ctx.run.recoveryEnabled) return Promise.resolve();
  let snapshot = null;
  let failed = false;
  if (!window.RC5Resume || !RC5Resume.available()) {
    failed = true;
  } else {
    try {
      snapshot = serializeState(ctx.state);
    } catch (e) {
      failed = true;
    }
  }
  ctx.persistChain = ctx.persistChain.then(async () => {
    if (!ctx.run.recoveryEnabled) return;
    if (failed || snapshot === null) {
      await failRecoveryWrite(ctx);
      return;
    }
    try {
      await RC5Resume.putSession(ctx.state.id, snapshot);
    } catch (e) {
      await failRecoveryWrite(ctx);
    }
  });
  return ctx.persistChain;
}

async function prepareRecovery(run) {
  let ok = false;
  if (window.RC5Resume && RC5Resume.available()) {
    try {
      await RC5Resume.pruneExpired(Date.now());
      if (RC5Resume.locksAvailable()) ok = await RC5Resume.probe();
    } catch (e) { ok = false; }
  }
  run.recoveryEnabled = ok;
  if (ok) clearRecoveryWarningIfOnly();
  else showRecoveryWarning(false);
  return ok;
}

// ---------------------------------------------------------------------------
// Source hashing (first pass before Create / recovery, second pass ordered)
// ---------------------------------------------------------------------------
function renderHashProgress(file, read, startTime) {
  const pct = file.size > 0 ? Math.floor(read * 100 / file.size) : 0;
  $("fileBar").style.width = Math.min(100, pct) + "%";
  $("filePct").textContent = Math.min(100, pct) + "%";
  $("speedLine").textContent = "1/2 · HASHING FILE (SHA-256)";
  const elapsed = Math.max(0.001, (performance.now() - startTime) / 1000);
  const speed = read / elapsed;
  $("fileMeta").textContent = `${formatBytes(file.size)} · ${formatBytes(Math.round(speed))}/s`;
  if (typeof setProgressTitle === "function") setProgressTitle(Math.min(100, pct));
}

async function hashFileOnce(run, file, hashWorker) {
  await hashWorker.call("hashStart", {});
  let offset = 0;
  const startTime = performance.now();
  renderHashProgress(file, 0, startTime);
  while (offset < file.size) {
    checkAbort(run.signal);
    const end = Math.min(offset + HASH_CHUNK, file.size);
    let buf;
    try {
      buf = await file.slice(offset, end).arrayBuffer();
    } catch (e) {
      checkAbort(run.signal);
      throw new UploadError("source_changed", MSG_SOURCE_CHANGED);
    }
    checkAbort(run.signal);
    if (!(buf instanceof ArrayBuffer) || buf.byteLength !== end - offset) {
      throw new UploadError("source_changed", MSG_SOURCE_CHANGED);
    }
    await hashWorker.call("hashUpdate", { data: buf }, [buf]);
    offset = end;
    renderHashProgress(file, offset, startTime);
  }
  checkAbort(run.signal);
  const hex = await hashWorker.call("hashEnd", {});
  checkAbort(run.signal);
  if (!isHex64(hex)) throw new UploadError("encryption", MSG_ENCRYPTION);
  return hex;
}

// ---------------------------------------------------------------------------
// Worker / seal pool lifecycle
// ---------------------------------------------------------------------------
function closeRunWorkers(run) {
  if (!run || !run.workers) return;
  for (const w of run.workers) {
    try { w.close(); } catch (e) { /* ignore */ }
  }
  run.workers.clear();
}

function makeSealPool(workers) {
  const free = workers.slice();
  const waiters = [];
  return {
    take() {
      if (free.length) return Promise.resolve(free.shift());
      return new Promise((resolve) => waiters.push(resolve));
    },
    give(worker) {
      if (waiters.length) waiters.shift()(worker);
      else free.push(worker);
    },
  };
}

async function initSealPool(ctx) {
  const workers = [];
  try {
    for (let i = 0; i < SEAL_POOL_SIZE; i++) {
      const w = RC5.worker();
      workers.push(w);
      ctx.run.workers.add(w);
    }
    for (const w of workers) {
      const secretCopy = new Uint8Array(ctx.state.secret);
      await w.call("init", {
        secret: secretCopy,
        id: ctx.state.id,
        count: ctx.state.totalParts,
      });
    }
  } catch (e) {
    for (const w of workers) {
      try { w.close(); } catch (ignored) { /* ignore */ }
      ctx.run.workers.delete(w);
    }
    throw new UploadError("encryption", MSG_ENCRYPTION);
  }
  ctx.sealPool = makeSealPool(workers);
}

// ---------------------------------------------------------------------------
// Status and manifest validation
// ---------------------------------------------------------------------------
function validateStatusData(ctx, data) {
  const state = ctx.state;
  const expiresOk = Number.isInteger(data.expiresAt) && data.expiresAt > 0 &&
    (state.v === 2 ? true : data.expiresAt === state.expiresAt);
  if (!isPlainObject(data) || data.uploadId !== state.id ||
      (data.status !== "uploading" && data.status !== "ready") ||
      data.totalParts !== state.totalParts ||
      data.compressionMode !== state.compressionMode ||
      !expiresOk ||
      !Array.isArray(data.parts)) {
    throw new UploadError("verify", MSG_VERIFY);
  }
  if (state.v === 2 && data.expiresAt !== state.expiresAt) {
    state.expiresAt = data.expiresAt;
  }
  const serverParts = new Map();
  for (const p of data.parts) {
    if (!isPlainObject(p) || !Number.isInteger(p.partNo) ||
        p.partNo < 1 || p.partNo > state.totalParts || serverParts.has(p.partNo) ||
        !Number.isInteger(p.storedSize) || p.storedSize < MIN_RECORD ||
        p.storedSize > MAX_RECORD || !isHex64(p.sha256)) {
      throw new UploadError("verify", MSG_VERIFY);
    }
    const expected = state.parts[String(p.partNo)];
    if (!expected || expected.storedSize !== p.storedSize ||
        expected.sha256 !== p.sha256) {
      throw new UploadError("verify", MSG_VERIFY);
    }
    serverParts.set(p.partNo, p);
  }
  if (data.status === "ready") {
    if (serverParts.size !== state.totalParts || !state.manifest ||
        typeof data.etag !== "string" || !/^"[0-9a-f]{64}"$/.test(data.etag)) {
      throw new UploadError("verify", MSG_VERIFY);
    }
  } else if (state.manifest && serverParts.size !== state.totalParts) {
    throw new UploadError("verify", MSG_VERIFY);
  }
  ctx.committed = ctx.committed || new Map();
  for (const [n, p] of serverParts) ctx.committed.set(n, p);
  return data;
}

function manifestMatchesState(ctx, manifest) {
  const state = ctx.state;
  if (!isPlainObject(manifest) || manifest.version !== VERSION ||
      manifest.id !== state.id || manifest.name !== state.name ||
      manifest.mime !== state.mime || manifest.size !== state.size ||
      manifest.sha256 !== state.originalSha256 || manifest.count !== state.totalParts ||
      !Array.isArray(manifest.parts) || manifest.parts.length !== state.totalParts) {
    return false;
  }
  for (let n = 1; n <= state.totalParts; n++) {
    const expected = state.parts[String(n)];
    const got = manifest.parts[n - 1];
    if (!expected || !isPlainObject(got) || got.storedSize !== expected.storedSize ||
        got.sha256 !== expected.sha256) {
      return false;
    }
  }
  return true;
}

async function verifyStoredManifest(ctx, manifestBytes) {
  if (!(manifestBytes instanceof Uint8Array) || manifestBytes.length < MIN_RECORD ||
      manifestBytes.length > MAX_MANIFEST) {
    throw new UploadError("verify", MSG_VERIFY);
  }
  const worker = await ctx.sealPool.take();
  try {
    const copy = manifestBytes.slice();
    let opened;
    try {
      opened = await worker.call("openManifest", { body: copy.buffer }, [copy.buffer]);
    } catch (e) {
      throw new UploadError("verify", MSG_VERIFY);
    }
    if (!manifestMatchesState(ctx, opened)) {
      throw new UploadError("verify", MSG_VERIFY);
    }
  } finally {
    ctx.sealPool.give(worker);
  }
}

function buildManifest(ctx) {
  const state = ctx.state;
  const parts = [];
  for (let n = 1; n <= state.totalParts; n++) {
    const expected = state.parts[String(n)];
    if (!expected) throw new UploadError("verify", MSG_VERIFY);
    parts.push({ storedSize: expected.storedSize, sha256: expected.sha256 });
  }
  return {
    version: VERSION,
    id: state.id,
    name: state.name,
    mime: state.mime,
    size: state.size,
    sha256: state.originalSha256,
    count: state.totalParts,
    parts,
  };
}

async function sealAndStoreManifest(ctx) {
  if (ctx.committed.size !== ctx.state.totalParts) {
    throw new UploadError("verify", MSG_VERIFY);
  }
  const manifest = buildManifest(ctx);
  const worker = await ctx.sealPool.take();
  try {
    let body;
    try {
      body = await worker.call("sealManifest", { manifest });
    } catch (e) {
      throw new UploadError("encryption", MSG_ENCRYPTION);
    }
    if (!(body instanceof ArrayBuffer) || body.byteLength < MIN_RECORD ||
        body.byteLength > MAX_MANIFEST) {
      throw new UploadError("encryption", MSG_ENCRYPTION);
    }
    const bytes = new Uint8Array(body);
    ctx.state.manifest = bytes;
    await persistState(ctx);
    return bytes;
  } finally {
    ctx.sealPool.give(worker);
  }
}

// ---------------------------------------------------------------------------
// Upload progress and part upload
// ---------------------------------------------------------------------------
function renderUploadProgress(ctx, overridePhase) {
  const state = ctx.state;
  if (overridePhase) ctx.phase = overridePhase;
  let doneBytes = 0;
  for (const n of ctx.doneSet) {
    doneBytes += partRangeFor(n, state).length;
  }
  let pendingBytes = 0;
  for (const [n, fraction] of ctx.pending) {
    if (ctx.doneSet.has(n)) continue;
    const len = partRangeFor(n, state).length;
    pendingBytes += Math.floor(len * Math.min(1, Math.max(0, fraction || 0)));
  }
  const shown = Math.min(state.size, doneBytes + pendingBytes);
  const pct = ctx.completed ? 100 :
    (ctx.phase === "VERIFYING" ? 99 : Math.min(99, Math.floor(shown * 100 / state.size)));
  $("fileBar").style.width = pct + "%";
  $("filePct").textContent = pct + "%";
  if (!queueCtl && typeof setProgressTitle === "function") setProgressTitle(pct);
  const elapsed = Math.max(0.001, (performance.now() - (ctx.startTime || performance.now())) / 1000);
  const speed = shown / elapsed;
  const eta = speed > 0 && shown < state.size
    ? ` · ETA ${Math.ceil((state.size - shown) / speed)}s` : "";
  $("fileMeta").textContent = `${formatBytes(state.size)} · ${formatBytes(Math.round(speed))}/s${eta}`;
  $("speedLine").textContent = `2/2 · ${ctx.phase} · part ${ctx.doneSet.size}/${state.totalParts}` +
    (ctx.retries ? ` · retries ${ctx.retries}` : "");
  let raw = 0, gzip = 0, original = 0, stored = 0;
  for (const n of ctx.doneSet) {
    const exp = state.parts[String(n)];
    if (!exp) continue;
    original += partRangeFor(n, state).length;
    stored += exp.storedSize;
    if (exp.encoding === "gzip") gzip++; else raw++;
  }
  $("compressionLine").textContent =
    `${state.compressionMode.toUpperCase()} · RAW ${raw} · GZIP ${gzip} · ` +
    `${original} B → ${stored} B · SAVED ${original - stored} B`;
}

async function sendPartWithRetry(ctx, n, body, signal) {
  const state = ctx.state;
  let attempt = 0;
  let reacquire = 0;
  let queueWaits = 0;
  const url = `/api/uploads/${encodeURIComponent(state.id)}/parts/${n}`;
  for (;;) {
    checkAbort(signal);
    if (state.v !== 2 && isExpiredNow(state.expiresAt)) throw new UploadError("expired", MSG_EXPIRED);
    if (!isCanonicalId(ctx.ticket)) throw new UploadError("request", "QUEUE RESPONSE INVALID");
    attempt++;
    const headers = {
      "Content-Type": "application/octet-stream",
      "X-Write-Token": state.writeToken,
      "X-Upload-Ticket": ctx.ticket,
    };
    if (attempt > 1) headers["X-Transfer-Retry"] = "1";
    let result = null;
    try {
      result = await sendXHR(signal, url, headers, body, (fraction) => {
        ctx.pending.set(n, fraction);
        renderUploadProgress(ctx, "UPLOADING");
      });
    } catch (err) {
      const e = normalizeError(err, signal);
      if (["cancelled", "unload", "expired", "verify", "security", "queue_expired"].includes(e.kind)) {
        throw e;
      }
      result = null;
    }
    if (result) {
      if (result.status === 204) {
        ctx.pending.delete(n);
        return;
      }
      if (result.status === 202) {
        ctx.pending.delete(n);
        let data = null;
        try { data = JSON.parse(result.text || ""); } catch (e) { data = null; }
        const q = data && data.queue;
        if (!q) throw new UploadError("request", "QUEUE RESPONSE INVALID");
        if (++queueWaits > 10) throw new UploadError("transient", "QUEUE UNAVAILABLE - TRY AGAIN");
        await ensureQueueReady(ctx, q);
        attempt = Math.max(0, attempt - 1);
        continue;
      }
      if (result.status === 409) {
        ctx.pending.delete(n);
        if (isTicketConflict(result.text)) {
          if (++reacquire > 3) throw new UploadError("transient", MSG_TRANSIENT);
          const status = await refreshStatus(ctx, signal);
          if (status.status !== "uploading" || !status.queue) {
            throw new UploadError("verify", MSG_VERIFY);
          }
          await ensureQueueReady(ctx, status.queue);
          attempt = Math.max(0, attempt - 1);
          continue;
        }
        throw new UploadError("verify", "UPLOAD CONFLICT - START A NEW UPLOAD");
      }
      if (result.status === 410) throw new UploadError("expired", MSG_EXPIRED);
      if ([400, 403, 404, 413].includes(result.status)) {
        throw new UploadError("verify", "UPLOAD REJECTED - START A NEW UPLOAD");
      }
    }
    ctx.pending.delete(n);
    const delay = retryDelay(result, attempt);
    if (!delay) throw new UploadError("transient", MSG_TRANSIENT);
    ctx.retries++;
    renderUploadProgress(ctx, "UPLOADING");
    await sleep(delay, signal);
  }
}

async function sealPersistUpload(ctx, n, buf, signal) {
  const state = ctx.state;
  const worker = await ctx.sealPool.take();
  try {
    checkAbort(signal);
    let sealed;
    try {
      sealed = await worker.call("sealPart", {
        data: buf,
        index: n,
        mode: state.compressionMode,
      }, [buf]);
    } catch (err) {
      throw normalizeError(err, signal);
    }
    if (!sealed || !(sealed.body instanceof ArrayBuffer) ||
        !isHex64(sealed.sha256) ||
        (sealed.encoding !== "raw" && sealed.encoding !== "gzip")) {
      throw new UploadError("encryption", MSG_ENCRYPTION);
    }
    const body = sealed.body;
    if (body.byteLength < MIN_RECORD || body.byteLength > MAX_RECORD) {
      throw new UploadError("encryption", MSG_ENCRYPTION);
    }
    if ((state.compressionMode === "off" && sealed.encoding !== "raw") ||
        (state.compressionMode === "force" && sealed.encoding !== "gzip")) {
      throw new UploadError("encryption", MSG_ENCRYPTION);
    }
    const expected = {
      storedSize: body.byteLength,
      sha256: sealed.sha256,
      encoding: sealed.encoding,
    };
    state.parts[String(n)] = expected;
    await persistState(ctx);
    checkAbort(signal);
    ctx.pending.set(n, 0);
    await sendPartWithRetry(ctx, n, body, signal);
    ctx.doneSet.add(n);
    ctx.committed.set(n, expected);
    ctx.pending.delete(n);
    renderUploadProgress(ctx, "UPLOADING");
  } finally {
    ctx.sealPool.give(worker);
  }
}

function makeSemaphore(count) {
  let free = count;
  const waiters = [];
  return {
    acquire() {
      if (free > 0) { free--; return Promise.resolve(); }
      return new Promise((resolve) => waiters.push(resolve));
    },
    release() {
      if (waiters.length) waiters.shift()();
      else free++;
    },
  };
}

async function uploadPipeline(ctx) {
  const state = ctx.state;
  const run = ctx.run;
  const total = state.totalParts;
  ctx.doneSet = new Set(ctx.committed.keys());
  ctx.pending = new Map();
  ctx.retries = 0;
  ctx.startTime = performance.now();
  ctx.phase = "UPLOADING";
  renderUploadProgress(ctx);

  await ctx.hashWorker.call("hashStart", {});
  const internal = new AbortController();
  let firstError = null;
  const fail = (err) => {
    const e = normalizeError(err, internal.signal);
    if (!firstError) firstError = e;
    if (!internal.signal.aborted) internal.abort(e);
  };
  const onUserAbort = () => {
    const e = abortError(run.signal);
    if (!firstError) firstError = e;
    if (!internal.signal.aborted) internal.abort(e);
  };
  run.signal.addEventListener("abort", onUserAbort, { once: true });

  const sem = makeSemaphore(PUT_CONCURRENCY);
  const active = new Set();
  try {
    for (let n = 1; n <= total; n++) {
      if (internal.signal.aborted) break;
      if (state.v !== 2 && isExpiredNow(state.expiresAt)) { fail(new UploadError("expired", MSG_EXPIRED)); break; }
      await sem.acquire();
      if (internal.signal.aborted) { sem.release(); break; }
      const range = partRangeFor(n, state);
      let buf;
      try {
        const ab = await ctx.file.slice(range.start, range.end).arrayBuffer();
        if (internal.signal.aborted) {
          sem.release();
          throw abortError(internal.signal);
        }
        if (!(ab instanceof ArrayBuffer) || ab.byteLength !== range.length) {
          sem.release();
          throw new UploadError("source_changed", MSG_SOURCE_CHANGED);
        }
        buf = ab;
      } catch (e) {
        if (e instanceof UploadError && e.kind !== "cancelled" && e.kind !== "unload") {
          fail(e);
        } else if (!internal.signal.aborted) {
          sem.release();
          fail(e);
        }
        break;
      }
      let handedOff = false;
      try {
        if (ctx.committed.has(n) && ctx.doneSet.has(n)) {
          await ctx.hashWorker.call("hashUpdate", { data: buf }, [buf]);
          sem.release();
        } else {
          await ctx.hashWorker.call("hashUpdate", { data: buf }, []);
          if (internal.signal.aborted) { sem.release(); break; }
          const task = (async () => {
            try {
              await sealPersistUpload(ctx, n, buf, internal.signal);
            } catch (e) {
              fail(e);
            } finally {
              ctx.pending.delete(n);
              sem.release();
            }
          })();
          active.add(task);
          task.finally(() => active.delete(task));
          handedOff = true;
        }
      } catch (e) {
        if (!handedOff) sem.release();
        fail(e);
        break;
      }
      if (internal.signal.aborted) break;
    }
    await Promise.all(Array.from(active));
  } finally {
    run.signal.removeEventListener("abort", onUserAbort);
  }
  if (firstError) throw firstError;
  if (internal.signal.aborted) throw abortError(internal.signal);
  ctx.phase = "VERIFYING";
  renderUploadProgress(ctx);
  const secondHash = await ctx.hashWorker.call("hashEnd", {});
  checkAbort(run.signal);
  if (secondHash !== state.originalSha256) {
    throw new UploadError("source_changed", MSG_SOURCE_CHANGED);
  }
}

// ---------------------------------------------------------------------------
// Complete and link handoff
// ---------------------------------------------------------------------------
async function postCompleteWithRetry(ctx, manifestBytes) {
  const state = ctx.state;
  const run = ctx.run;
  let attempt = 0;
  let reacquire = 0;
  let queueWaits = 0;
  const url = `/api/uploads/${encodeURIComponent(state.id)}/complete`;
  for (;;) {
    checkAbort(run.signal);
    if (state.v !== 2 && isExpiredNow(state.expiresAt)) throw new UploadError("expired", MSG_EXPIRED);
    if (!isCanonicalId(ctx.ticket)) throw new UploadError("request", "QUEUE RESPONSE INVALID");
    attempt++;
    const headers = {
      "Content-Type": "application/octet-stream",
      "X-Write-Token": state.writeToken,
      "X-Upload-Ticket": ctx.ticket,
    };
    if (attempt > 1) headers["X-Transfer-Retry"] = "1";
    let result = null;
    try {
      result = await requestJSON(run.signal, "POST", url,
        { headers, body: manifestBytes }, 300000);
    } catch (e) {
      const err = normalizeError(e, run.signal);
      if (["cancelled", "unload", "expired", "verify", "security"].includes(err.kind)) {
        throw err;
      }
      result = null;
    }
    if (result) {
      if (result.status === 200) {
        const d = result.data;
        if (!isPlainObject(d) || d.uploadId !== state.id ||
            typeof d.etag !== "string" || !/^"[0-9a-f]{64}"$/.test(d.etag)) {
          if (attempt >= 3) {
            throw new UploadError("transient", MSG_COMPLETE_TRANSIENT);
          }
          await sleep(300 * Math.pow(2, attempt - 1), run.signal);
          continue;
        }
        return d;
      }
      if (result.status === 202) {
        const q = result.data && result.data.queue;
        if (!q) throw new UploadError("request", "QUEUE RESPONSE INVALID");
        if (++queueWaits > 10) throw new UploadError("transient", "QUEUE UNAVAILABLE - TRY AGAIN");
        await ensureQueueReady(ctx, q);
        attempt = Math.max(0, attempt - 1);
        continue;
      }
      if (result.status === 409) {
        if (isTicketConflict(result.text)) {
          if (++reacquire > 3) throw new UploadError("transient", MSG_COMPLETE_TRANSIENT);
          const status = await refreshStatus(ctx);
          if (status.status === "uploading" && status.queue) {
            await ensureQueueReady(ctx, status.queue);
          } else if (status.status !== "ready") {
            throw new UploadError("verify", MSG_VERIFY);
          }
          attempt = Math.max(0, attempt - 1);
          continue;
        }
        throw new UploadError("verify", "COMPLETE CONFLICT - START A NEW UPLOAD");
      }
      if (result.status === 410) throw new UploadError("expired", MSG_EXPIRED);
      if ([400, 403, 404, 413].includes(result.status)) {
        throw new UploadError("verify", "COMPLETE REJECTED - START A NEW UPLOAD");
      }
    }
    const delay = retryDelay(result, attempt);
    if (!delay) throw new UploadError("transient", MSG_COMPLETE_TRANSIENT);
    ctx.retries++;
    renderUploadProgress(ctx);
    await sleep(delay, run.signal);
  }
}

function buildTrustedLink(ctx) {
  const origin = trustedOrigin();
  if (!origin) throw new UploadError("security", MSG_SECURITY);
  let path;
  try {
    path = RC5.link(ctx.state.id, ctx.state.secret);
  } catch (e) {
    throw new UploadError("verify", MSG_VERIFY);
  }
  if (typeof path !== "string" || !path.startsWith(`/d/${ctx.state.id}#v1.`)) {
    throw new UploadError("verify", MSG_VERIFY);
  }
  const link = origin + path;
  try {
    const u = new URL(link);
    if (u.origin !== origin || u.pathname !== `/d/${ctx.state.id}` ||
        u.search || !u.hash.startsWith("#v1.")) {
      throw new Error("bad link");
    }
  } catch (e) {
    throw new UploadError("verify", MSG_VERIFY);
  }
  return link;
}

function showShare(link, expiresAt) {
  hideQueuePanel();
  $("shareCard").style.display = "block";
  $("shareUrl").textContent = link;
  if (expiresAt && typeof startCountdown === "function") {
    startCountdown($("shareMeta"), expiresAt);
  } else {
    $("shareMeta").textContent = "expires in 7 days";
  }
  $("copyBtn").onclick = async () => {
    const ok = await copyText(link);
    toast(ok ? "COPIED - KEEP IT SECRET" : "COPY FAILED - SELECT THE LINK (IT IS SECRET)");
    if (ok && window.AudioEngine) AudioEngine.sfx("copy");
  };
  $("resetBtn").onclick = resetUploadUi;
  const wrap = $("qrWrap");
  wrap.textContent = "";
  try {
    if (typeof qrcode === "function") {
      const qr = qrcode(0, "M");
      qr.addData(link);
      qr.make();
      wrap.innerHTML = qr.createImgTag(4, 4);
      const img = wrap.querySelector("img");
      if (img) { img.className = "qr"; img.style.imageRendering = "pixelated"; }
    }
  } catch (e) {
    wrap.textContent = "";
    toast("QR UNAVAILABLE - COPY THE LINK");
  }
  $("uploadBtn").disabled = true;
  $("cancelBtn").style.display = "none";
  if (window.AudioEngine) AudioEngine.sfx("success");
  toast("DONE");
}

function resetUploadUi() {
  RC5.showDigest();
  selectedFile = null;
  $("filePanel").style.display = "none";
  $("shareCard").style.display = "none";
  $("shareUrl").textContent = "-";
  $("qrWrap").textContent = "";
  $("shareMeta").textContent = "-";
  $("fileInput").value = "";
  $("uploadBtn").disabled = true;
  $("cancelBtn").style.display = "none";
  $("fileBar").style.width = "0%";
  $("filePct").textContent = "0%";
  $("speedLine").textContent = "-";
  $("compressionLine").textContent = "-";
  $("fileMeta").textContent = "-";
  hideQueuePanel();
  if (typeof setProgressTitle === "function") setProgressTitle(0);
}

// ---------------------------------------------------------------------------
// Upload flow orchestration and cleanup
// ---------------------------------------------------------------------------
async function runSessionLock(run, id, fn, onBusy) {
  if (!window.RC5Resume) return fn();
  try {
    return await RC5Resume.withLock(id, fn);
  } catch (e) {
    if (e && e.message === "session busy") {
      if (onBusy) {
        try { await onBusy(); } catch (ignored) { /* ignore */ }
      }
      throw new UploadError("busy", MSG_BUSY);
    }
    throw e;
  }
}

async function abandonSession(ctx, err) {
  if (!ctx || ctx.run.unload || ctx.abandoned) return;
  if (ctx.serverCompleted) return;
  ctx.abandoned = true;
  stopQueuePoll(err);
  await deleteLocalRecovery(ctx.state.id);
  const explicitCancel = !!(err && err.kind === "cancelled");
  // A resumed record may be stale (for example after a local storage failure).
  // Never auto-DELETE remote data from an unverifiable stale record; leave it
  // for TTL cleanup. An explicit user cancel still cancels remote data.
  if (ctx.resumed && !explicitCancel) return;
  await cancelServerUpload(ctx.state.id, ctx.state.writeToken);
}

async function runLockedUpload(ctx, fn) {
  try {
    await fn();
  } catch (raw) {
    const err = normalizeError(raw, ctx.run.signal);
    if (["cancelled", "source_changed", "verify", "expired", "encryption", "request"].includes(err.kind)) {
      await abandonSession(ctx, err);
    }
    throw err;
  }
}

async function createUpload(run, file, meta) {
  const payload = {
    version: VERSION,
    count: meta.count,
  };
  if (run.policyMode === "hours") payload.expiryHours = run.expiryHours;
  else payload.expiryDays = run.expiryDays;
  const res = await requestJSON(run.signal, "POST", "/api/uploads", {
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  }, 15000);
  if (!res.ok) {
    if (res.status === 400) throw new UploadError("request", "UPLOAD REQUEST REJECTED");
    if (res.status === 429) throw new UploadError("transient", "RATE LIMITED - TRY AGAIN LATER");
    if (res.status === 503) throw new UploadError("transient", "QUEUE FULL - TRY AGAIN LATER");
    if (res.status === 507) throw new UploadError("transient", "INSUFFICIENT STORAGE");
    throw new UploadError("transient", "COULD NOT START UPLOAD");
  }
  const data = res.data;
  const valid = isPlainObject(data) && isCanonicalId(data.uploadId) &&
    isWriteToken(data.writeToken) &&
    ["off", "auto", "force"].includes(data.compressionMode) &&
    data.chunkSize === PART_SIZE && data.totalParts === meta.count &&
    Number.isInteger(data.expiresAt) && data.expiresAt > 0 && isPlainObject(data.queue);
  if (!valid) {
    if (isPlainObject(data) && typeof data.uploadId === "string" &&
        typeof data.writeToken === "string") {
      await cancelServerUpload(data.uploadId, data.writeToken);
    }
    throw new UploadError("request", "SERVER RESPONSE INVALID - UPLOAD STOPPED");
  }
  try {
    validateQueue(data.queue);
  } catch (e) {
    await cancelServerUpload(data.uploadId, data.writeToken);
    throw new UploadError("request", "SERVER RESPONSE INVALID - UPLOAD STOPPED");
  }
  return data;
}

function buildFreshState(created, meta, originalSha256, secret, run) {
  const state = {
    v: run.policyMode === "hours" ? 2 : 1,
    id: created.uploadId,
    secret,
    writeToken: created.writeToken,
    chunkSize: created.chunkSize,
    totalParts: created.totalParts,
    compressionMode: created.compressionMode,
    expiresAt: created.expiresAt,
    name: meta.name,
    mime: meta.mime,
    size: meta.size,
    lastModified: meta.lastModified,
    originalSha256,
    createdAt: Math.floor(Date.now() / 1000),
    parts: {},
    manifest: null,
    ticket: "",
  };
  if (run.policyMode === "hours") state.expiryHours = run.expiryHours;
  else state.expiryDays = run.expiryDays;
  return state;
}

async function performUploadSession(ctx) {
  await uploadPipeline(ctx);
  if (ctx.committed.size !== ctx.state.totalParts) {
    throw new UploadError("verify", MSG_VERIFY);
  }
  if (ctx.state.manifest) {
    await verifyStoredManifest(ctx, ctx.state.manifest);
  } else {
    await sealAndStoreManifest(ctx);
  }
  ctx.phase = "VERIFYING";
  renderUploadProgress(ctx);
  const completeData = await postCompleteWithRetry(ctx, ctx.state.manifest);
  if (completeData && Number.isInteger(completeData.expiresAt) && completeData.expiresAt > 0) {
    ctx.state.expiresAt = completeData.expiresAt;
  }
  ctx.serverCompleted = true;
  ctx.completed = true;
  renderUploadProgress(ctx, "DONE");
  const link = buildTrustedLink(ctx);
  showShare(link, ctx.state.expiresAt);
  try {
    if (window.RC5Resume && RC5Resume.available()) {
      await RC5Resume.deleteSession(ctx.state.id);
    }
  } catch (e) { /* link already handed off; best effort cleanup */ }
  try { ctx.state.secret.fill(0); } catch (e) { /* ignore */ }
}

async function performResume(ctx) {
  const status = await refreshStatus(ctx);
  if (status.status === "uploading") {
    if (!status.queue) throw new UploadError("verify", MSG_VERIFY);
    await ensureQueueReady(ctx, status.queue);
  } else if (status.status !== "ready") {
    throw new UploadError("verify", MSG_VERIFY);
  }
  await initSealPool(ctx);
  await performUploadSession(ctx);
}

async function uploadFlow(run, file) {
  const preflight = securityStatus();
  if (!preflight.ok) throw new UploadError("security", preflight.message);
  const meta = validateFileMeta(file);
  await prepareRecovery(run);
  const hashWorker = RC5.worker();
  run.hashWorker = hashWorker;
  run.workers.add(hashWorker);
  const originalSha256 = await hashFileOnce(run, file, hashWorker);
  checkAbort(run.signal);
  RC5.showDigest(originalSha256);
  $("speedLine").textContent = "1/2 · HASH COMPLETE";

  let match = null;
  if (run.recoveryEnabled) {
    let sessions = [];
    try { sessions = await RC5Resume.listSessions(); }
    catch (e) { sessions = []; }
    if (run.recoveryEnabled) {
      const candidates = sessions.filter((entry) =>
        entry && entry.state && isMatchingState(entry.state, meta, originalSha256));
      if (candidates.length) match = pickSession(candidates);
    }
  }
  if (match) {
    run.uploadId = match.id;
    return runSessionLock(run, match.id, async () => {
      let state;
      try {
        const loaded = await RC5Resume.loadSession(match.id);
        state = runtimeStateFromLoaded(loaded);
      } catch (e) {
        await deleteLocalRecovery(match.id);
        throw new UploadError("verify", MSG_VERIFY);
      }
      if (!isMatchingState(state, meta, originalSha256)) {
        await deleteLocalRecovery(match.id);
        throw new UploadError("verify", MSG_VERIFY);
      }
      if (state.v !== 2 && isExpiredNow(state.expiresAt)) {
        await deleteLocalRecovery(match.id);
        throw new UploadError("expired", MSG_EXPIRED);
      }
      if (!isRecoveryPolicyCompatible(state)) {
        throw new UploadError("policy_mismatch", "SAVED UPLOAD POLICY CHANGED - START A NEW UPLOAD");
      }
      if (state.v === 2) {
        syncExpiryChoice(state.expiryHours);
        run.expiryHours = state.expiryHours;
      } else {
        syncExpiryChoice(state.expiryDays);
        run.expiryDays = state.expiryDays;
      }
      const ctx = makeContext(run, state, file, hashWorker, true);
      run.ctx = ctx;
      await runLockedUpload(ctx, async () => { await performResume(ctx); });
    }, null);
  }

  const created = await createUpload(run, file, meta);
  const secret = new Uint8Array(32);
  crypto.getRandomValues(secret);
  const state = buildFreshState(created, meta, originalSha256, secret, run);
  const q = validateQueue(created.queue);
  state.ticket = q.ticketId;
  run.uploadId = state.id;
  return runSessionLock(run, state.id, async () => {
    const ctx = makeContext(run, state, file, hashWorker);
    ctx.ticket = q.ticketId;
    ctx.run.ticket = q.ticketId;
    run.ctx = ctx;
    await runLockedUpload(ctx, async () => {
      await persistState(ctx);
      await ensureQueueReady(ctx, q);
      await initSealPool(ctx);
      await performUploadSession(ctx);
    });
  }, async () => { await cancelServerUpload(state.id, state.writeToken); });
}

// ---------------------------------------------------------------------------
// Public UI handlers
// ---------------------------------------------------------------------------
function selectFile(f) {
  if (activeRun) return;
  const st = securityStatus();
  if (!st.ok) {
    showSecurityWarning(st);
    toast(st.message.split(" — ")[0]);
    return;
  }
  if (!uploadPolicy) {
    showPolicyWarning(policyError || "POLICY UNAVAILABLE — COULD NOT LOAD SERVER UPLOAD POLICY. RELOAD TO RETRY.");
    toast("UPLOAD POLICY UNAVAILABLE");
    return;
  }
  RC5.showDigest();
  let meta;
  try {
    meta = validateFileMeta(f);
  } catch (e) {
    selectedFile = null;
    $("uploadBtn").disabled = true;
    toast(e instanceof UploadError ? e.message : "FILE NOT SUPPORTED");
    return;
  }
  selectedFile = f;
  $("filePanel").style.display = "block";
  $("fileName").textContent = f.name;
  $("fileName").title = f.name;
  $("fileMeta").textContent = `${formatBytes(f.size)} · encrypted in browser`;
  $("fileBar").style.width = "0%";
  $("filePct").textContent = "0%";
  $("speedLine").textContent = "READY";
  $("compressionLine").textContent = "-";
  $("shareCard").style.display = "none";
  $("shareUrl").textContent = "-";
  $("qrWrap").textContent = "";
  $("uploadBtn").disabled = false;
}

async function startUpload() {
  if (activeRun || !selectedFile) return;
  const st = securityStatus();
  if (!st.ok) {
    showSecurityWarning(st);
    toast("ENCRYPTED UPLOAD BLOCKED");
    return;
  }
  if (!uploadPolicy) {
    showPolicyWarning(policyError || "POLICY UNAVAILABLE — COULD NOT LOAD SERVER UPLOAD POLICY. RELOAD TO RETRY.");
    toast("UPLOAD POLICY UNAVAILABLE");
    return;
  }
  const controller = new AbortController();
  const run = {
    controller,
    signal: controller.signal,
    file: selectedFile,
    policyMode: uploadPolicy.mode,
    expiryDays: uploadPolicy.mode === "days" ? expiryDays : null,
    expiryHours: uploadPolicy.mode === "hours" ? expiryHours : null,
    uploadId: null,
    ticket: null,
    ctx: null,
    hashWorker: null,
    workers: new Set(),
    recoveryEnabled: false,
    unload: false,
    completed: false,
  };
  activeRun = run;
  RC5.showDigest();
  $("uploadBtn").disabled = true;
  $("cancelBtn").style.display = "inline-block";
  $("shareCard").style.display = "none";
  const startedAt = performance.now();
  run.startedAt = startedAt;
  if (window.AudioEngine) AudioEngine.sfx("start");
  try {
    await uploadFlow(run, run.file);
  } catch (raw) {
    const err = normalizeError(raw, run.signal);
    if (err.kind === "source_changed" || err.kind === "verify") RC5.showDigest();
    if (err.kind === "unload") {
      // Page is navigating away: keep encrypted state for recovery.
    } else if (err.kind === "cancelled") {
      $("speedLine").textContent = "CANCELLED";
      toast("CANCELLED");
    } else {
      $("speedLine").textContent = "UPLOAD STOPPED";
      toast(err.message || MSG_TRANSIENT);
    }
  } finally {
    closeRunWorkers(run);
    try {
      const secret = run.ctx && run.ctx.state && run.ctx.state.secret;
      if (secret && typeof secret.fill === "function") secret.fill(0);
    } catch (e) { /* ignore */ }
    stopQueuePoll(null);
    if (activeRun === run) activeRun = null;
    $("cancelBtn").style.display = "none";
    const shared = $("shareCard").style.display === "block";
    if (!shared) {
      $("uploadBtn").disabled = !selectedFile || !securityStatus().ok;
    }
  }
}

function cancelUpload() {
  const run = activeRun;
  if (!run) return;
  $("speedLine").textContent = MSG_CANCELLED;
  $("cancelBtn").style.display = "none";
  toast(MSG_CANCELLED);
  if (run.ticket) {
    const ticket = run.ticket;
    try { QueueUI.release(ticket); } catch (e) { /* ignore */ }
  }
  stopQueuePoll(new UploadError("cancelled", MSG_CANCELLED));
  run.controller.abort(new UploadError("cancelled", MSG_CANCELLED));
  if (window.AudioEngine) AudioEngine.sfx("click");
}

// ---------------------------------------------------------------------------
// File input / expiry choice / controls
// ---------------------------------------------------------------------------
const drop = $("drop"), fileInput = $("fileInput");
drop.addEventListener("click", () => fileInput.click());
["dragenter", "dragover"].forEach((e) => drop.addEventListener(e, (ev) => {
  ev.preventDefault();
  drop.classList.add("over");
}));
["dragleave", "drop"].forEach((e) => drop.addEventListener(e, (ev) => {
  ev.preventDefault();
  drop.classList.remove("over");
}));
drop.addEventListener("drop", (ev) => {
  const f = ev.dataTransfer && ev.dataTransfer.files && ev.dataTransfer.files[0];
  if (f) selectFile(f);
});
fileInput.addEventListener("change", () => {
  if (fileInput.files && fileInput.files[0]) selectFile(fileInput.files[0]);
});

function formatLimitLabel(bytes, mode) {
  const gib = 1024 * 1024 * 1024;
  if (bytes >= gib && bytes % gib === 0) {
    return `${bytes / gib} ${mode === "hours" ? "GiB" : "GB"}`;
  }
  return formatBytes(bytes);
}

function formatExpiryUnit(value, mode) {
  const unit = mode === "hours" ? "hour" : "day";
  return `${value} ${unit}${value === 1 ? "" : "s"}`;
}

function validatePolicy(raw) {
  if (!isPlainObject(raw)) throw new Error("invalid policy");
  if (!Number.isSafeInteger(raw.maxFileBytes) || raw.maxFileBytes < 1) {
    throw new Error("invalid maxFileBytes");
  }
  const maxParts = Math.ceil(raw.maxFileBytes / PART_SIZE);
  if (maxParts < 1 || maxParts > MAX_PARTS) {
    throw new Error("invalid maxParts");
  }
  const hasHours = Array.isArray(raw.expiryHours);
  const hasDays = Array.isArray(raw.expiryDays);
  if (hasHours === hasDays) throw new Error("invalid expiry mode");

  const mode = hasHours ? "hours" : "days";
  const choices = hasHours ? raw.expiryHours : raw.expiryDays;
  const def = hasHours ? raw.defaultExpiryHours : raw.defaultExpiryDays;
  if (choices.length === 0 || !choices.every((v) => Number.isInteger(v) && v > 0)) {
    throw new Error("invalid expiry choices");
  }
  if (!Number.isInteger(def) || !choices.includes(def)) {
    throw new Error("invalid default expiry");
  }
  return {
    mode,
    maxFileBytes: raw.maxFileBytes,
    maxParts,
    choices: choices.slice(),
    defaultChoice: def,
  };
}

function updatePolicyCopy(policy, selectedValue) {
  const limitLabel = formatLimitLabel(policy.maxFileBytes, policy.mode);
  const sub = document.querySelector(".sub");
  if (sub) {
    sub.textContent = `No sign-up. Up to ${limitLabel}. Link expires in ${formatExpiryUnit(selectedValue, policy.mode)}. Possession = access.`;
  }
  const hint = $("dropHint");
  if (hint) {
    hint.textContent = `or choose a file — max ${limitLabel}, one file only`;
  }
}

function syncExpiryChoice(value) {
  if (!uploadPolicy || !uploadPolicy.choices.includes(value)) return;
  if (uploadPolicy.mode === "hours") expiryHours = value;
  else expiryDays = value;
  const attr = uploadPolicy.mode === "hours" ? "data-hours" : "data-days";
  document.querySelectorAll(`#expiryRow .seg[${attr}]`).forEach((b) => {
    const on = parseInt(b.getAttribute(attr), 10) === value;
    b.classList.toggle("active", on);
    b.setAttribute("aria-pressed", on ? "true" : "false");
  });
  updatePolicyCopy(uploadPolicy, value);
}

function applyPolicyToUI(policy) {
  const row = $("expiryRow");
  if (row) {
    row.textContent = "";
    const label = document.createElement("span");
    label.className = "expiry-label";
    label.textContent = "EXPIRES IN";
    row.appendChild(label);
    const attr = policy.mode === "hours" ? "data-hours" : "data-days";
    const unit = policy.mode === "hours" ? "HOUR" : "DAY";
    for (const val of policy.choices) {
      const btn = document.createElement("button");
      btn.className = "seg";
      btn.type = "button";
      btn.setAttribute(attr, String(val));
      btn.setAttribute("aria-pressed", "false");
      btn.textContent = `[ ${val} ${unit}${val === 1 ? "" : "S"} ]`;
      btn.addEventListener("click", () => {
        syncExpiryChoice(val);
        if (window.AudioEngine) AudioEngine.sfx("click");
      });
      row.appendChild(btn);
    }
  }
  syncExpiryChoice(policy.defaultChoice);
}

async function loadPolicy() {
  try {
    const res = await fetch("/api/policy", { cache: "no-store" });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const raw = await res.json();
    const policy = validatePolicy(raw);
    uploadPolicy = policy;
    policyError = null;
    clearPolicyWarning();
    applyPolicyToUI(policy);
    return policy;
  } catch (e) {
    uploadPolicy = null;
    policyError = "POLICY UNAVAILABLE — COULD NOT LOAD SERVER UPLOAD POLICY. RELOAD TO RETRY.";
    showPolicyWarning(policyError);
    return null;
  }
}

$("uploadBtn").addEventListener("click", startUpload);
$("cancelBtn").addEventListener("click", cancelUpload);
$("queueCancel").addEventListener("click", cancelUpload);

window.addEventListener("pagehide", () => {
  const run = activeRun;
  if (!run) return;
  run.unload = true;
  if (run.ticket) {
    try { QueueUI.release(run.ticket); } catch (e) { /* ignore */ }
  }
  try {
    run.controller.abort(new UploadError("unload", "UPLOAD INTERRUPTED"));
  } catch (e) { /* ignore */ }
  try {
    stopQueuePoll(new UploadError("unload", "UPLOAD INTERRUPTED"));
  } catch (e) { /* ignore */ }
});

// init accent
if (window.initAccent) initAccent();
document.querySelectorAll(".accent-chip").forEach((el) => {
  el.addEventListener("click", () => applyAccent(el.dataset.accent));
});

// volume + mute
const volSlider = document.getElementById("volSlider");
const muteBtn = document.getElementById("muteBtn");
function applyVolume() {
  let v = 0.3;
  try { v = parseFloat(localStorage.getItem("volume") || "0.3"); } catch (e) { /* ignore */ }
  const muted = AudioEngine.isMuted();
  if (volSlider) volSlider.value = v;
  if (window.AudioEngine && AudioEngine.ctx) {
    if (AudioEngine.musicGain) AudioEngine.musicGain.gain.value = muted ? 0 : v;
    if (AudioEngine.sfxGain) AudioEngine.sfxGain.gain.value = muted ? 0 : Math.min(1, v * 2);
    if (AudioEngine.audioEl) { AudioEngine.audioEl.volume = muted ? 0 : v; AudioEngine.audioEl.muted = muted; }
  }
  if (muteBtn) {
    muteBtn.textContent = muted ? "MUTED" : "MUTE";
    muteBtn.setAttribute("aria-label", muted ? "Unmute audio" : "Mute audio");
  }
}
if (volSlider) volSlider.addEventListener("input", () => {
  const v = parseFloat(volSlider.value);
  try { localStorage.setItem("volume", v); } catch (e) { /* ignore */ }
  applyVolume();
});
if (muteBtn) muteBtn.addEventListener("click", () => {
  const muted = AudioEngine.isMuted();
  try { localStorage.setItem("muted", muted ? "0" : "1"); } catch (e) { /* ignore */ }
  applyVolume();
  if (window.AudioEngine) AudioEngine.sfx("click");
});
applyVolume();

// update page title with progress
const _origTitle = document.title;
function setProgressTitle(pct) {
  if (pct > 0 && pct < 100) document.title = pct + "% — " + _origTitle;
  else document.title = _origTitle;
}
window.setProgressTitle = setProgressTitle;

if (window.QueueUI) QueueUI.startLaneStatus($("laneStatus"));

async function initSecurityAndRecovery() {
  // rc.4 stored plaintext metadata in localStorage; mandatory rc.5 never
  // resumes old uploads and must not leave that plaintext behind.
  try { localStorage.removeItem("pendingUpload"); } catch (e) { /* ignore */ }
  const st = securityStatus();
  if (!st.ok) {
    showSecurityWarning(st);
    return;
  }
  let recoveryOk = false;
  if (window.RC5Resume && RC5Resume.available()) {
    try {
      await RC5Resume.pruneExpired(Date.now());
      if (RC5Resume.locksAvailable()) recoveryOk = await RC5Resume.probe();
    } catch (e) { recoveryOk = false; }
  }
  if (!recoveryOk) showRecoveryWarning(false);
  else clearRecoveryWarningIfOnly();
  await loadPolicy();
}
initSecurityAndRecovery();
