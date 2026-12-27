const $ = (id) => document.getElementById(id);
const toast = (msg) => { const t=$("toast"); if(!t) return; t.textContent=msg; t.style.display="block"; clearTimeout(toast._t); toast._t=setTimeout(()=>t.style.display="none",2000); };

const c = document.getElementById("rain"); const ctx = c.getContext("2d");
const chars = "01アイウエオカキクケコサシスセソ";
let cols, drops;
function resizeRain(){ c.width=innerWidth; c.height=innerHeight; cols=Math.floor(c.width/16); drops=Array(cols).fill(1);}
resizeRain(); addEventListener("resize", resizeRain);
function drawRain(){ ctx.fillStyle="rgba(5,10,5,0.08)"; ctx.fillRect(0,0,c.width,c.height); ctx.fillStyle="#39ff14"; ctx.font="14px monospace";
  for(let i=0;i<drops.length;i++){ const ch=chars[Math.floor(Math.random()*chars.length)]; ctx.fillText(ch,i*16,drops[i]*16); if(drops[i]*16>c.height && Math.random()>0.975) drops[i]=0; drops[i]++; }
  if(!matchMedia("(prefers-reduced-motion: reduce)").matches) requestAnimationFrame(drawRain); }
drawRain();

const id = location.pathname.replace(/^\/d\//,"").replace(/\/$/,"");

let downloadState = "idle";
let activeQueueTicket = null;
let confirmReason = null;
let confirmTicket = null;
let lastFocus = null;

const sendFileBtn = $("sendFileBtn");
const leaveConfirm = $("leaveConfirm");

function setDownloadState(state) {
  downloadState = state;
  if (!sendFileBtn) return;
  sendFileBtn.textContent = (state === "waiting" || state === "expired" || state === "notfound")
    ? "[ BACK TO UPLOAD ]"
    : "[ SEND A FILE ]";
}

function needsLeaveConfirm() {
  return downloadState === "downloading" || downloadState === "waiting";
}

function openLeaveConfirm() {
  confirmReason = downloadState;
  confirmTicket = activeQueueTicket;
  $("leaveDetail").textContent = confirmReason === "waiting"
    ? "Your queue place will be cancelled."
    : "Your download will stop.";
  lastFocus = document.activeElement;
  if (typeof leaveConfirm.showModal === "function") {
    if (!leaveConfirm.open) leaveConfirm.showModal();
  } else {
    leaveConfirm.setAttribute("open", "");
  }
  $("stayBtn").focus();
}

function closeLeaveConfirm() {
  if (typeof leaveConfirm.close === "function" && leaveConfirm.open) leaveConfirm.close();
  else leaveConfirm.removeAttribute("open");
  confirmReason = null;
  confirmTicket = null;
  if (lastFocus && lastFocus.focus) lastFocus.focus();
}

async function leaveNow() {
  if (confirmReason === "waiting" && confirmTicket) {
    if (queueCtl) {
      queueCtl.stop();
      queueCtl = null;
    }
    try {
      await fetch(`/api/queue/${encodeURIComponent(confirmTicket)}`, { method: "DELETE" });
    } catch (e) {}
    if (queueWaitReject) {
      queueWaitReject(new Error("cancelled"));
      queueWaitReject = null;
    }
  }
  activeQueueTicket = null;
  location.href = "/";
}

if (sendFileBtn) {
  sendFileBtn.addEventListener("click", (e) => {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    if (needsLeaveConfirm()) {
      e.preventDefault();
      openLeaveConfirm();
    }
  });
}
$("stayBtn").addEventListener("click", closeLeaveConfirm);
$("leaveBtn").addEventListener("click", () => { leaveNow(); });
leaveConfirm.addEventListener("cancel", (e) => {
  e.preventDefault();
  closeLeaveConfirm();
});
leaveConfirm.addEventListener("click", (e) => {
  if (e.target === leaveConfirm) closeLeaveConfirm();
});

// ---------------------------------------------------------------------------
// E2EE download client (e2ee-v1) — decrypts and verifies in the browser.
// ---------------------------------------------------------------------------
const E2EE_VERSION = "e2ee-v1";
const PART_SIZE = 4 * 1024 * 1024;
const MAX_COUNT = 2560;
const MAX_TRANSFER_SIZE = 10 * 1024 * 1024 * 1024;
const MAX_PART_BODY = PART_SIZE + 65536 + 29;
const MAX_MANIFEST_BODY = 512 * 1024;
const MAX_INFO_BODY = 64 * 1024;
const MAX_BLOB_SIZE = 64 * 1024 * 1024;
const HEX64 = /^[0-9a-f]{64}$/;
const QUOTED_ETAG = /^"[0-9a-f]{64}"$/;
const ID_RE = /^[A-Za-z0-9_-]{22}$/;
const MAX_RETRIES = 5;
const WINDOWS_RESERVED = new Set([
  "CON", "PRN", "AUX", "NUL",
  ...Array.from({ length: 9 }, (_, i) => "COM" + (i + 1)),
  ...Array.from({ length: 9 }, (_, i) => "LPT" + (i + 1)),
]);

let queueCtl = null;
let queueWaitReject = null;
let session = null;
let downloadBusy = false;

function formatBytes(n){ if(n<1024) return Math.round(n)+" B"; const u=["KB","MB","GB","TB"]; let i=-1; do{n/=1024;i++;}while(n>=1024 && i<u.length-1); return n.toFixed(1)+" "+u[i]; }

function sanitizeFileName(name) {
  let out = String(name).replace(/[<>:"/\\|?*\u0000-\u001f\u007f]/g, "_");
  out = out.replace(/^ +| +$/g, "");
  out = out.replace(/[. ]+$/g, "");
  if (!out) out = "download.bin";
  const base = out.split(".")[0].replace(/[ .]+$/g, "").toUpperCase();
  if (WINDOWS_RESERVED.has(base)) out = "_" + out;
  return out;
}

function validId(value) {
  if (typeof value !== "string" || !ID_RE.test(value)) return false;
  let bin;
  try { bin = atob(value.replace(/-/g, "+").replace(/_/g, "/") + "=="); }
  catch (e) { return false; }
  if (bin.length !== 16) return false;
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "") === value;
}

function stripFragment() {
  try {
    if (location.href.includes("#")) {
      history.replaceState(null, "", location.pathname + location.search);
    }
  } catch (e) {}
}

function showFatalError(code, message, hint) {
  $("statusLine").textContent = message;
  const panel = $("infoPanel");
  if (panel) panel.style.display = "none";
  const area = $("downloadArea");
  if (!area) return;
  area.textContent = "";
  const wrap = document.createElement("div");
  wrap.className = "err-page";
  const codeEl = document.createElement("div");
  codeEl.className = "code";
  codeEl.textContent = code;
  const msgEl = document.createElement("div");
  msgEl.className = "msg";
  msgEl.textContent = message;
  const hintEl = document.createElement("div");
  hintEl.className = "msg";
  hintEl.style.marginTop = "8px";
  hintEl.textContent = hint || "Ask the sender for a new link.";
  wrap.append(codeEl, msgEl, hintEl);
  area.appendChild(wrap);
}

async function readBoundedStreamBytes(res, maxBytes) {
  if (!res.body) {
    const buf = new Uint8Array(await res.arrayBuffer());
    if (buf.length > maxBytes) throw new Error("response_too_large");
    return buf;
  }
  const reader = res.body.getReader();
  const chunks = [];
  let total = 0;
  try {
    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      if (!value || value.length === 0) continue;
      total += value.length;
      if (total > maxBytes) {
        try { await reader.cancel(); } catch (e) {}
        throw new Error("response_too_large");
      }
      chunks.push(value);
    }
  } catch (e) {
    try { await reader.cancel(); } catch (e2) {}
    throw e;
  }
  const out = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) { out.set(chunk, offset); offset += chunk.length; }
  return out;
}

// JSON endpoints may be transparently gzip/br-decoded by the browser behind a
// proxy. Limit the decoded byte stream; ignore the compressed Content-Length
// (it cannot match the decoded body size).
async function readJSONBytes(res, maxBytes) {
  return readBoundedStreamBytes(res, maxBytes);
}

// Ciphertext (manifest and stream) is never HTTP-compressed/transformed.
async function readCiphertextBytes(res, maxBytes) {
  if (res.headers.get("Content-Encoding")) {
    try { res.body?.cancel?.(); } catch (e) {}
    throw new Error("content_encoding");
  }
  const lenHeader = res.headers.get("Content-Length");
  if (lenHeader !== null) {
    if (!/^\d+$/.test(lenHeader.trim())) throw new Error("invalid_content_length");
    if (Number(lenHeader) > maxBytes) {
      try { res.body?.cancel?.(); } catch (e) {}
      throw new Error("response_too_large");
    }
  }
  return readBoundedStreamBytes(res, maxBytes);
}

async function fetchBounded(url, { method = "GET", maxBytes, timeoutMs = 20000, ciphertext = false } = {}) {
  const controller = new AbortController();
  let timedOut = false;
  const timer = setTimeout(() => {
    timedOut = true;
    controller.abort();
  }, timeoutMs);
  try {
    let res;
    try {
      res = await fetch(url, {
        method,
        cache: "no-store",
        credentials: "omit",
        referrerPolicy: "no-referrer",
        signal: controller.signal,
      });
    } catch (e) {
      throw new Error(timedOut ? "network_timeout" : "network_error");
    }
    try {
      const bytes = ciphertext
        ? await readCiphertextBytes(res, maxBytes)
        : await readJSONBytes(res, maxBytes);
      return { status: res.status, headers: res.headers, bytes };
    } catch (e) {
      if (timedOut || (e && (e.name === "AbortError" || e.name === "TypeError"))) {
        throw new Error(timedOut ? "network_timeout" : "network_error");
      }
      throw e;
    }
  } finally {
    clearTimeout(timer);
  }
}

function parseJSONBytes(bytes) {
  return JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(bytes));
}

function validateInfo(raw, expectedId) {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) throw new Error("invalid_info");
  if (raw.version !== E2EE_VERSION) throw new Error("unsupported_version");
  if (raw.id !== expectedId) throw new Error("invalid_info");
  if (!Number.isInteger(raw.count) || raw.count < 1 || raw.count > MAX_COUNT) throw new Error("invalid_info");
  if (!Number.isInteger(raw.size) || raw.size < raw.count * 30 || raw.size > raw.count * MAX_PART_BODY) {
    throw new Error("invalid_info");
  }
  if (typeof raw.etag !== "string" || !QUOTED_ETAG.test(raw.etag)) throw new Error("invalid_info");
  if (!Number.isInteger(raw.expiresAt) || raw.expiresAt <= 0) throw new Error("invalid_info");
  if (raw.downloads !== undefined && (!Number.isInteger(raw.downloads) || raw.downloads < 0)) throw new Error("invalid_info");
  if (raw.downloadLimit !== undefined && (!Number.isInteger(raw.downloadLimit) || raw.downloadLimit < 0)) throw new Error("invalid_info");
  return {
    version: E2EE_VERSION,
    id: raw.id,
    count: raw.count,
    size: raw.size,
    etag: raw.etag,
    expiresAt: raw.expiresAt,
    expiryDays: Number.isInteger(raw.expiryDays) ? raw.expiryDays : null,
    downloads: raw.downloads || 0,
    downloadLimit: raw.downloadLimit || 0,
  };
}

function validateManifest(manifest, info, expectedId) {
  if (!manifest || typeof manifest !== "object" || Array.isArray(manifest)) throw new Error("invalid_manifest");
  if (manifest.version !== E2EE_VERSION || manifest.id !== expectedId || manifest.count !== info.count) {
    throw new Error("invalid_manifest");
  }
  if (typeof manifest.name !== "string" || manifest.name.length < 1 || manifest.name.length > 255) {
    throw new Error("invalid_manifest");
  }
  if (!Number.isInteger(manifest.size) || manifest.size < 1 || manifest.size > MAX_TRANSFER_SIZE) {
    throw new Error("invalid_manifest");
  }
  if (Math.ceil(manifest.size / PART_SIZE) !== manifest.count) throw new Error("invalid_manifest");
  if (typeof manifest.sha256 !== "string" || !HEX64.test(manifest.sha256)) throw new Error("invalid_manifest");
  if (!Array.isArray(manifest.parts) || manifest.parts.length !== manifest.count) throw new Error("invalid_manifest");
  let total = 0;
  const parts = [];
  for (const part of manifest.parts) {
    if (!part || typeof part !== "object") throw new Error("invalid_manifest");
    if (!Number.isInteger(part.storedSize) || part.storedSize < 30 || part.storedSize > MAX_PART_BODY) {
      throw new Error("invalid_manifest");
    }
    if (typeof part.sha256 !== "string" || !HEX64.test(part.sha256)) throw new Error("invalid_manifest");
    total += part.storedSize;
    if (!Number.isSafeInteger(total)) throw new Error("invalid_manifest");
    parts.push({ storedSize: part.storedSize, sha256: part.sha256 });
  }
  if (total !== info.size) throw new Error("invalid_manifest");
  if (typeof manifest.mime !== "string" || manifest.mime.length > 255) throw new Error("invalid_manifest");
  return {
    version: E2EE_VERSION,
    id: manifest.id,
    name: sanitizeFileName(manifest.name),
    mime: manifest.mime,
    size: manifest.size,
    sha256: manifest.sha256,
    count: manifest.count,
    parts,
  };
}

function renderReady(info, manifest) {
  $("infoPanel").style.display = "";
  $("statusLine").textContent = "Ready to download.";
  RC5.showDigest(manifest.sha256);
  const area = $("downloadArea");
  area.textContent = "";
  const panel = document.createElement("div");
  panel.className = "panel";
  const nameEl = document.createElement("div");
  nameEl.className = "download-name";
  nameEl.textContent = manifest.name;
  const meta = document.createElement("div");
  meta.className = "muted";
  const sizeEl = document.createElement("span");
  sizeEl.textContent = formatBytes(manifest.size);
  const expEl = document.createElement("span");
  expEl.id = "expLeft";
  expEl.className = "countdown";
  expEl.textContent = "-";
  meta.append(sizeEl, document.createTextNode(" · "), expEl);
  const limitEl = document.createElement("div");
  limitEl.className = "muted";
  limitEl.textContent = info.downloadLimit > 0
    ? Math.max(0, info.downloadLimit - info.downloads) + " downloads remaining"
    : "unlimited downloads";
  const noteEl = document.createElement("div");
  noteEl.className = "muted";
  noteEl.textContent = "End-to-end encrypted. Keep the full link private.";
  panel.append(nameEl, meta, limitEl, noteEl);
  const row = document.createElement("div");
  row.className = "row";
  row.style.marginTop = "16px";
  const btn = document.createElement("button");
  btn.className = "btn";
  btn.id = "dlBtn";
  btn.type = "button";
  btn.textContent = "[ DOWNLOAD ]";
  row.appendChild(btn);
  const prog = document.createElement("div");
  prog.className = "panel";
  prog.id = "dlProgress";
  prog.style.display = "none";
  const bar = document.createElement("div");
  bar.className = "bar";
  bar.id = "dlProgressBar";
  bar.setAttribute("role", "progressbar");
  bar.setAttribute("aria-label", "Download progress");
  bar.setAttribute("aria-valuemin", "0");
  bar.setAttribute("aria-valuemax", "100");
  bar.setAttribute("aria-valuenow", "0");
  const barSpan = document.createElement("span");
  barSpan.id = "dlBar";
  barSpan.style.width = "0%";
  bar.appendChild(barSpan);
  const metaEl = document.createElement("div");
  metaEl.className = "muted";
  metaEl.id = "dlMeta";
  metaEl.style.marginTop = "6px";
  metaEl.textContent = "-";
  prog.append(bar, metaEl);
  area.append(panel, row, prog);
  startCountdown(expEl, info.expiresAt);
  btn.addEventListener("click", () => { startDownload(); });
}

async function load() {
  const fragment = location.hash || "";
  stripFragment();
  if (!window.RC5 || typeof RC5.supported !== "function" || typeof RC5.worker !== "function" || typeof RC5.parse !== "function") {
    showFatalError("BROWSER NOT SUPPORTED", "Encrypted downloads need Web Crypto, Workers, and a modern browser. Use HTTPS in a supported browser.", "Open this link over HTTPS in a supported browser.");
    return;
  }
  let supported = false;
  try { supported = RC5.supported() === true; } catch (e) { supported = false; }
  if (!supported) {
    if (window.isSecureContext !== true) {
      showFatalError("HTTPS REQUIRED", "Open this link over HTTPS. Encrypted downloads require a secure connection.", "Use the HTTPS link from the sender.");
    } else {
      showFatalError("BROWSER NOT SUPPORTED", "Encrypted downloads need Web Crypto, Workers, and a modern browser. Use HTTPS in a supported browser.", "Open this link over HTTPS in a supported browser.");
    }
    return;
  }
  if (!validId(id)) {
    setDownloadState("notfound");
    showFatalError("404", "File not found.");
    return;
  }
  if (!fragment) {
    showFatalError("KEY REQUIRED", "This link is missing its decryption key. Ask the sender for the full link.");
    return;
  }
  let secret = null;
  let worker = null;
  try {
    secret = RC5.parse(fragment);
  } catch (e) {
    showFatalError("INVALID KEY", "This link has an invalid decryption key. Ask the sender for the full link.");
    return;
  }
  try {
    const infoResult = await fetchBounded(`/api/downloads/${encodeURIComponent(id)}?info=1`, {
      maxBytes: MAX_INFO_BODY,
    });
    if (infoResult.status === 410) {
      try { secret.fill(0); } catch (e) {}
      setDownloadState("expired");
      showFatalError("EXPIRED", "This link has expired. Ask the sender for a new link.");
      return;
    }
    if (infoResult.status === 404) {
      try { secret.fill(0); } catch (e) {}
      setDownloadState("notfound");
      showFatalError("404", "File not found or not ready.");
      return;
    }
    if (infoResult.status !== 200) throw new Error("info_unavailable");
    const info = validateInfo(parseJSONBytes(infoResult.bytes), id);

    const manifestResult = await fetchBounded(`/api/downloads/${encodeURIComponent(id)}?manifest=1`, {
      maxBytes: MAX_MANIFEST_BODY,
      ciphertext: true,
    });
    if (manifestResult.status === 410) {
      try { secret.fill(0); } catch (e) {}
      setDownloadState("expired");
      showFatalError("EXPIRED", "This link has expired. Ask the sender for a new link.");
      return;
    }
    if (manifestResult.status === 404) {
      try { secret.fill(0); } catch (e) {}
      setDownloadState("notfound");
      showFatalError("404", "File not found or not ready.");
      return;
    }
    if (manifestResult.status !== 200) throw new Error("manifest_unavailable");
    if (manifestResult.bytes.length < 30) throw new Error("invalid_manifest");

    worker = RC5.worker();
    await worker.call("init", { secret, id, count: info.count });
    try { secret.fill(0); } catch (e) {}
    secret = null;
    const manifestBytes = manifestResult.bytes;
    const opened = await worker.call("openManifest", { body: manifestBytes.buffer }, [manifestBytes.buffer]);
    const manifest = validateManifest(opened, info, id);
    session = { info, manifest, worker };
    worker = null;
    renderReady(info, manifest);
  } catch (e) {
    if (secret) { try { secret.fill(0); } catch (e2) {} }
    if (worker) { try { worker.close(); } catch (e2) {} }
    const msg = e && e.message;
    if (msg === "unsupported_version" || msg === "invalid_version") {
      setDownloadState("notfound");
      showFatalError("UNSUPPORTED FORMAT", "Unsupported transfer format. Ask the sender for a new link.");
    } else if (msg === "network_timeout") {
      setDownloadState("notfound");
      showFatalError("TIMEOUT", "The download service timed out. Check your connection and reload this page.", "Check your connection and try again.");
    } else if (msg === "network_error") {
      setDownloadState("notfound");
      showFatalError("CONNECTION ERROR", "Could not reach the download service. Check your connection and reload this page.", "Check your connection and try again.");
    } else if (msg === "info_unavailable" || msg === "manifest_unavailable") {
      setDownloadState("notfound");
      showFatalError("DOWNLOAD API", "Download service unavailable. Try again later.");
    } else {
      setDownloadState("notfound");
      showFatalError("CANNOT VERIFY", "Cannot verify this transfer. The link or the encrypted data may be damaged.");
    }
  }
}

function hideQueuePanel() {
  const panel = $("queuePanel");
  if (panel) panel.style.display = "none";
  if (window.QueueUI && QueueUI.restoreTitle) QueueUI.restoreTitle();
  if (window.QueueUI && QueueUI.refreshLaneStatus) QueueUI.refreshLaneStatus();
}

function showQueuePanel(rank, waiting, eta) {
  const panel = $("queuePanel");
  if (!panel) return;
  panel.style.display = "block";
  $("queueRank").textContent = `Waiting for your turn, #${rank}`;
  $("queueEta").textContent = "estimate: " + QueueUI.fmtEta(eta);
  QueueUI.setRank(rank);
  if (QueueUI.refreshLaneStatus) QueueUI.refreshLaneStatus();
  panel.classList.remove("rank-pop");
  void panel.offsetWidth;
  panel.classList.add("rank-pop");
}

async function waitForDownload(ticketId) {
  if (!ticketId) throw new Error("cancelled");
  return new Promise((resolve, reject) => {
    let lastRank = 0;
    activeQueueTicket = ticketId;
    setDownloadState("waiting");
    queueWaitReject = reject;
    showQueuePanel(1, 1, null);
    queueCtl = QueueUI.poll(ticketId, {
      onStatus(st) {
        if (st.state === "active") {
          queueCtl = null;
          queueWaitReject = null;
          setDownloadState("downloading");
          hideQueuePanel();
          toast("YOUR TURN - starting");
          QueueUI.beepOnTurn();
          resolve();
          return;
        }
        if (st.state === "waiting") {
          const rank = st.position || 1;
          $("queueRank").textContent = `Waiting for your turn, #${rank}`;
          $("queueEta").textContent = "estimate: " + QueueUI.fmtEta(st.etaSeconds);
          $("queueMsg").textContent = "Another transfer is running. You start automatically. Keep this tab open.";
          QueueUI.setRank(rank);
          if (rank !== lastRank) {
            lastRank = rank;
            const panel = $("queuePanel");
            panel.classList.remove("rank-pop");
            void panel.offsetWidth;
            panel.classList.add("rank-pop");
          }
        }
      },
      onError() {
        $("queueMsg").textContent = "reconnecting... keep this tab open.";
      },
      onExpired() {
        queueCtl = null;
        queueWaitReject = null;
        activeQueueTicket = null;
        setDownloadState("idle");
        hideQueuePanel();
        reject(new Error("queue ticket expired"));
      },
    });
  });
}

function releaseActiveQueueTicket() {
  const ticket = activeQueueTicket;
  activeQueueTicket = null;
  if (!ticket) return;
  fetch(`/api/queue/${encodeURIComponent(ticket)}`, { method: "DELETE", keepalive: true, credentials: "omit" }).catch(() => {});
}

async function acquireDownload() {
  let result;
  try {
    result = await fetchBounded(`/api/downloads/${encodeURIComponent(id)}/queue`, {
      method: "POST",
      maxBytes: MAX_INFO_BODY,
    });
  } catch (e) {
    throw new Error("queue_failed");
  }
  if (result.status === 503) throw new Error("queue_full");
  if (result.status !== 200 && result.status !== 202) throw new Error("queue_failed");
  let st;
  try { st = parseJSONBytes(result.bytes); } catch (e) { throw new Error("queue_failed"); }
  if (!st || typeof st.ticketId !== "string" || !st.ticketId ||
      (st.state !== "active" && st.state !== "waiting")) {
    throw new Error("queue_failed");
  }
  activeQueueTicket = st.ticketId;
  if (st.state !== "active") {
    try { await waitForDownload(st.ticketId); }
    catch (e) { throw new Error(e && e.message === "cancelled" ? "cancelled" : "queue_failed"); }
  } else {
    setDownloadState("downloading");
  }
  return st;
}

function ticketURL(url) {
  return activeQueueTicket ? `${url}?ticket=${encodeURIComponent(activeQueueTicket)}` : url;
}

class FileSink {
  constructor(writable) { this.writable = writable; this.bytes = 0; }
  async write(bytes) {
    try { await this.writable.write(bytes); }
    catch (e) { throw new Error("write_failed"); }
    this.bytes += bytes.length;
  }
}

class BlobSink {
  constructor(maxBytes) { this.maxBytes = maxBytes; this.parts = []; this.bytes = 0; this.finished = false; }
  async write(bytes) {
    if (this.bytes + bytes.length > this.maxBytes) throw new Error("blob_too_large");
    this.parts.push(bytes.slice());
    this.bytes += bytes.length;
  }
  finish() {
    if (this.finished) throw new Error("blob_finished");
    this.finished = true;
    const blob = new Blob(this.parts, { type: "application/octet-stream" });
    this.parts = [];
    return blob;
  }
}

function updateProgress(plainWritten, totalSize, startedAt, retrying, retryText) {
  const pct = totalSize > 0 ? Math.min(100, Math.floor((plainWritten / totalSize) * 100)) : 0;
  const bar = $("dlBar");
  if (bar) bar.style.width = pct + "%";
  const pb = $("dlProgressBar");
  if (pb) pb.setAttribute("aria-valuenow", String(pct));
  const meta = $("dlMeta");
  if (!meta) return;
  if (retrying) {
    meta.textContent = `RECONNECTING ${retryText} · ${formatBytes(plainWritten)}/${formatBytes(totalSize)} saved temporarily`;
  } else {
    const speed = plainWritten / Math.max(0.001, (Date.now() - startedAt) / 1000);
    meta.textContent = `${formatBytes(plainWritten)}/${formatBytes(totalSize)} · ${formatBytes(speed)}/s`;
  }
}

function transientError(message) {
  const e = new Error(message);
  e.transient = true;
  return e;
}

async function streamAndDecrypt({ manifest, info, worker, sink }) {
  const parts = manifest.parts;
  const count = manifest.count;
  const startedAt = Date.now();
  let partIndex = 0;
  let verifiedOffset = 0;
  let plainWritten = 0;
  let resumeToken = null;
  let mustResume = false;
  let retries = 0;
  let queueWaits = 0;
  let requests = 0;
  try { await worker.call("hashStart", {}); }
  catch (e) { throw new Error("verify_failed"); }
  updateProgress(0, manifest.size, startedAt);

  while (partIndex < count) {
    requests++;
    if (requests > 20) throw new Error("verify_failed");
    const headers = { "X-Download-Resume": mustResume ? (resumeToken || "") : "new" };
    if (mustResume) {
      headers["Range"] = `bytes=${verifiedOffset}-`;
      headers["If-Range"] = info.etag;
    }
    if (retries > 0) headers["X-Transfer-Retry"] = "1";
    const controller = new AbortController();
    let timer = null;
    const arm = () => { if (timer) clearTimeout(timer); timer = setTimeout(() => controller.abort(), 45000); };
    const clear = () => { if (timer) { clearTimeout(timer); timer = null; } };
    try {
      let res = null;
      while (!res) {
        arm();
        let response;
        try {
          response = await fetch(ticketURL(`/api/downloads/${encodeURIComponent(id)}`), {
            method: "GET",
            headers,
            cache: "no-store",
            credentials: "omit",
            referrerPolicy: "no-referrer",
            signal: controller.signal,
          });
        } catch (e) {
          throw transientError("network_error");
        }
        arm();
        if (response.status === 202) {
          let qbytes;
          try {
            qbytes = await readJSONBytes(response, MAX_INFO_BODY);
          } catch (e) {
            try { response.body?.cancel?.(); } catch (e2) {}
            if (e && e.message === "response_too_large") throw new Error("queue_failed");
            throw transientError("network_error");
          }
          let q;
          try { q = parseJSONBytes(qbytes); } catch (e) { throw new Error("queue_failed"); }
          if (!q || typeof q.ticketId !== "string" || !q.ticketId) throw new Error("queue_failed");
          if (++queueWaits > 10) throw new Error("queue_failed");
          activeQueueTicket = q.ticketId;
          try { await waitForDownload(q.ticketId); }
          catch (e) { throw new Error(e && e.message === "cancelled" ? "cancelled" : "queue_failed"); }
          arm();
          continue;
        }
        if ([409, 502, 503, 504, 520, 521, 522, 523, 524].includes(response.status)) {
          try { response.body?.cancel?.(); } catch (e) {}
          throw transientError("http_retry");
        }
        if (response.status === 412 || response.status === 410 || response.status === 404) {
          try { response.body?.cancel?.(); } catch (e) {}
          throw new Error("cannot_resume");
        }
        if (response.status === 429) {
          try { response.body?.cancel?.(); } catch (e) {}
          throw new Error("rate_limited");
        }
        // HTTP/2 and streaming proxies can omit Content-Length. The authenticated
        // manifest still bounds every record and the verified total at EOF.
        const length = response.headers.get("Content-Length");
        if (length !== null && length !== String(info.size - verifiedOffset)) {
          throw new Error("invalid_response");
        }
        if (!mustResume) {
          if (response.status !== 200 ||
              response.headers.get("Content-Range") ||
              response.headers.get("ETag") !== info.etag ||
              response.headers.get("Content-Encoding")) {
            try { response.body?.cancel?.(); } catch (e) {}
            throw new Error("invalid_response");
          }
        } else {
          const wantRange = `bytes ${verifiedOffset}-${info.size - 1}/${info.size}`;
          if (response.status !== 206 ||
              response.headers.get("Content-Range") !== wantRange ||
              response.headers.get("ETag") !== info.etag ||
              response.headers.get("Content-Encoding")) {
            try { response.body?.cancel?.(); } catch (e) {}
            throw new Error("invalid_response");
          }
        }
        if (!response.body) throw new Error("invalid_response");
        mustResume = true;
        resumeToken = response.headers.get("X-Download-Resume") || null;
        res = response;
      }

      const reader = res.body.getReader();
      let partBuf = new Uint8Array(parts[partIndex].storedSize);
      let filled = 0;
      while (true) {
        arm();
        let chunk;
        try { chunk = await reader.read(); }
        catch (e) { throw transientError("network_error"); }
        arm();
        if (chunk.done) {
          if (partIndex < count) throw transientError("short_body");
          break;
        }
        const value = chunk.value;
        if (!value || value.length === 0) continue;
        let pos = 0;
        while (pos < value.length) {
          if (partIndex >= count) throw new Error("invalid_response");
          const need = parts[partIndex].storedSize - filled;
          const take = Math.min(need, value.length - pos);
          partBuf.set(value.subarray(pos, pos + take), filled);
          filled += take;
          pos += take;
          if (filled === parts[partIndex].storedSize) {
            const expected = Math.min(PART_SIZE, manifest.size - partIndex * PART_SIZE);
            if (!Number.isInteger(expected) || expected < 1) throw new Error("verify_failed");
            const bodyBuffer = partBuf.buffer;
            partBuf = null;
            let plainBuf;
            try {
              plainBuf = await worker.call("openPart", {
                body: bodyBuffer,
                index: partIndex + 1,
                expected,
                sha256: parts[partIndex].sha256,
              }, [bodyBuffer]);
            } catch (e) {
              throw new Error("verify_failed");
            }
            const plain = new Uint8Array(plainBuf);
            if (plain.length !== expected) throw new Error("verify_failed");
            try { await sink.write(plain); }
            catch (e) {
              throw new Error(e && e.message === "blob_too_large" ? "blob_too_large" : "write_failed");
            }
            const hashCopy = plain.slice();
            try {
              await worker.call("hashUpdate", { data: hashCopy.buffer }, [hashCopy.buffer]);
            } catch (e) {
              throw new Error("verify_failed");
            }
            plainWritten += expected;
            verifiedOffset += parts[partIndex].storedSize;
            partIndex++;
            updateProgress(plainWritten, manifest.size, startedAt);
            if (partIndex < count) {
              partBuf = new Uint8Array(parts[partIndex].storedSize);
              filled = 0;
            }
          }
        }
      }
    } catch (e) {
      clear();
      try { controller.abort(); } catch (e2) {}
      // Every authenticated part is already complete (only the trailing read
      // failed); there is nothing left to resume or retry.
      if (partIndex >= count && e && e.transient === true) continue;
      const msg = e && e.message ? e.message : "invalid_response";
      const transient = !!(e && e.transient === true);
      if (!transient) {
        const known = new Set([
          "verify_failed", "write_failed", "invalid_response", "cannot_resume",
          "queue_failed", "rate_limited", "blob_too_large", "cancelled",
        ]);
        throw new Error(known.has(msg) ? msg : "invalid_response");
      }
      if (retries >= MAX_RETRIES) throw new Error("cannot_resume");
      if (mustResume && !resumeToken) throw new Error("cannot_resume");
      retries++;
      updateProgress(plainWritten, manifest.size, startedAt, true, `${retries}/${MAX_RETRIES}`);
      const delay = Math.min(1000, 100 * Math.pow(2, retries - 1));
      await new Promise((resolve) => setTimeout(resolve, delay));
      continue;
    } finally {
      clear();
    }
  }

  let actual;
  try { actual = await worker.call("hashEnd", {}); }
  catch (e) { throw new Error("verify_failed"); }
  if (typeof actual !== "string" || !HEX64.test(actual) || actual !== manifest.sha256) {
    throw new Error("verify_failed");
  }
  if (plainWritten !== manifest.size) throw new Error("verify_failed");
  updateProgress(plainWritten, manifest.size, startedAt);
  return { bytes: plainWritten };
}

function deliverBlob(blob, name) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.rel = "noopener";
  a.style.display = "none";
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => {
    try { URL.revokeObjectURL(url); } catch (e) {}
  }, 1000);
}

function downloadErrorMessage(e) {
  const msg = e && e.message;
  if (msg === "cancelled") return { status: "Download cancelled.", toast: "DOWNLOAD CANCELLED" };
  if (msg === "queue_full") return { status: "Queue is full. Try again later.", toast: "QUEUE FULL - TRY LATER" };
  if (msg === "save_unavailable") {
    return {
      status: "This browser cannot save files on this device. Use Chrome or Edge over HTTPS or localhost.",
      toast: "SAVE NOT SUPPORTED",
    };
  }
  if (msg === "write_failed" || msg === "blob_too_large") {
    return { status: "Could not save the file. Download aborted.", toast: "SAVE FAILED - DOWNLOAD ABORTED" };
  }
  if (msg === "verify_failed" || msg === "invalid_response" || msg === "cannot_resume") {
    return { status: "Download verification failed. File discarded.", toast: "VERIFICATION FAILED - DOWNLOAD ABORTED" };
  }
  if (msg === "rate_limited") {
    return { status: "Download limit reached or busy. Try again later.", toast: "DOWNLOAD FAILED - TRY AGAIN" };
  }
  return { status: "Download failed. Try again.", toast: "DOWNLOAD FAILED - TRY AGAIN" };
}

async function startDownload() {
  if (!session || !session.info || !session.manifest || downloadBusy) return;
  const btn = $("dlBtn");
  if (!btn || btn.disabled) return;
  downloadBusy = true;
  btn.disabled = true;
  $("digestStatus").textContent = "EXPECTED SHA-256";
  setDownloadState("downloading");
  let writable = null;
  let mode = "blob";
  try {
    const info = session.info;
    const manifest = session.manifest;
    const safeName = manifest.name;
    const picker = window.showSaveFilePicker;
    if (typeof picker === "function") {
      mode = "file";
      let handle;
      try {
        handle = await picker.call(window, { suggestedName: safeName });
      } catch (e) {
        if (e && e.name === "AbortError") throw new Error("cancelled");
        throw new Error("save_unavailable");
      }
      if (!handle || typeof handle.createWritable !== "function") throw new Error("save_unavailable");
      await acquireDownload();
      try {
        writable = await handle.createWritable({ keepExistingData: false });
      } catch (e) {
        throw new Error("save_unavailable");
      }
    } else {
      if (manifest.size > MAX_BLOB_SIZE) {
        const message = "This file is larger than 64 MiB. Use a browser with File System Access support (Chrome or Edge over HTTPS or localhost).";
        $("statusLine").textContent = message;
        toast("NEEDS BROWSER SUPPORT FOR LARGE FILE");
        btn.disabled = false;
        setDownloadState("idle");
        downloadBusy = false;
        return;
      }
      mode = "blob";
      await acquireDownload();
    }

    const prog = $("dlProgress");
    if (prog) prog.style.display = "block";
    updateProgress(0, manifest.size, Date.now());
    const sink = mode === "file" ? new FileSink(writable) : new BlobSink(MAX_BLOB_SIZE);
    await streamAndDecrypt({ manifest, info, worker: session.worker, sink });

    // The full plaintext size and SHA-256 matched before any success state.
    if (mode === "file") {
      await writable.close();
      writable = null;
      if (prog) prog.style.display = "none";
      $("statusLine").textContent = "Download complete.";
      toast("SAVED");
    } else {
      const blob = sink.finish();
      deliverBlob(blob, safeName);
      if (prog) prog.style.display = "none";
      $("statusLine").textContent = "Download complete.";
      toast("DOWNLOAD STARTED");
    }
    activeQueueTicket = null;
    btn.disabled = false;
    setDownloadState("done");
    $("digestStatus").textContent = "SHA-256 MATCHED";
  } catch (e) {
    if (writable) {
      try { await writable.abort(); } catch (e2) {}
      writable = null;
    }
    releaseActiveQueueTicket();
    hideQueuePanel();
    const prog = $("dlProgress");
    if (prog) prog.style.display = "none";
    const info = downloadErrorMessage(e);
    $("statusLine").textContent = info.status;
    toast(info.toast);
    const b = $("dlBtn");
    if (b) b.disabled = false;
    if (downloadState !== "expired" && downloadState !== "notfound") setDownloadState("idle");
  } finally {
    downloadBusy = false;
  }
}

function cancelWaitingDownload() {
  if (queueCtl) queueCtl.cancel();
  queueCtl = null;
  activeQueueTicket = null;
  if (queueWaitReject) queueWaitReject(new Error("cancelled"));
  queueWaitReject = null;
  hideQueuePanel();
  setDownloadState("idle");
  const btn = $("dlBtn");
  if (btn) btn.disabled = false;
  toast("CANCELLED");
}
$("queueCancel").addEventListener("click", cancelWaitingDownload);
window.addEventListener("pagehide", () => {
  if (queueCtl) cancelWaitingDownload();
  if (session && session.worker) {
    try { session.worker.close(); } catch (e) {}
  }
});

if (window.QueueUI) QueueUI.startLaneStatus($("laneStatus"));

load().catch(() => {
  $("statusLine").textContent = "Could not load file details. Reload to retry.";
});

// accent
if (window.initAccent) initAccent();
document.querySelectorAll(".accent-chip").forEach(el => {
  el.addEventListener("click", () => applyAccent(el.dataset.accent));
});

// volume
const volSliderD = document.getElementById("volSlider");
const muteBtnD = document.getElementById("muteBtn");
function applyVolumeD() {
  let v = 0.3;
  try { v = parseFloat(localStorage.getItem("volume") || "0.3"); } catch (e) {}
  let muted = false;
  try { muted = localStorage.getItem("muted") === "1"; } catch (e) {}
  if (volSliderD) volSliderD.value = v;
  if (window.AudioEngine && AudioEngine.ctx) {
    if (AudioEngine.musicGain) AudioEngine.musicGain.gain.value = muted ? 0 : v;
    if (AudioEngine.sfxGain) AudioEngine.sfxGain.gain.value = muted ? 0 : Math.min(1, v*2);
    if (AudioEngine.audioEl) { AudioEngine.audioEl.volume = muted ? 0 : v; AudioEngine.audioEl.muted = muted; }
  }
  if (muteBtnD) muteBtnD.textContent = muted ? "MUTED" : "MUTE";
}
if (volSliderD) volSliderD.addEventListener("input", () => {
  const v = parseFloat(volSliderD.value);
  try { localStorage.setItem("volume", v); } catch (e) {}
  applyVolumeD();
});
if (muteBtnD) muteBtnD.addEventListener("click", () => {
  let muted = false;
  try { muted = localStorage.getItem("muted") === "1"; } catch (e) {}
  try { localStorage.setItem("muted", muted ? "0" : "1"); } catch (e) {}
  applyVolumeD();
  if (window.AudioEngine) AudioEngine.sfx("click");
});
applyVolumeD();
