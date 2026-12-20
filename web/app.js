const $ = (id) => document.getElementById(id);
const toast = (msg) => {
  const t = $("toast"); t.textContent = msg; t.style.display = "block";
  clearTimeout(toast._t); toast._t = setTimeout(() => t.style.display = "none", 2000);
};

// Theme
// Background is fixed near-black; only accents change (see theme.js).

// Matrix rain
const c = document.getElementById("rain");
const ctx = c.getContext("2d");
const chars = "01アイウエオカキクケコサシスセソタチツテトナニヌネノ";
let cols, drops;
function resizeRain() { c.width = innerWidth; c.height = innerHeight; cols = Math.floor(c.width/16); drops = Array(cols).fill(1); }
resizeRain(); addEventListener("resize", resizeRain);
function drawRain() {
  ctx.fillStyle = "rgba(5,10,5,0.08)"; ctx.fillRect(0,0,c.width,c.height);
  ctx.fillStyle = "#39ff14"; ctx.font = "14px monospace";
  for (let i=0;i<drops.length;i++){ const ch=chars[Math.floor(Math.random()*chars.length)];
    ctx.fillText(ch, i*16, drops[i]*16);
    if (drops[i]*16 > c.height && Math.random() > 0.975) drops[i]=0;
    drops[i]++;
  }
  if (!matchMedia("(prefers-reduced-motion: reduce)").matches) requestAnimationFrame(drawRain);
}
drawRain();

// State
let selectedFile = null;
let currentUpload = null; // {uploadId, chunkSize, totalParts}
let activeUpload = null;
let expiryDays = 7;
let currentQueueTicket = null;
let queueCtl = null;
let queueWaitReject = null;
let slotPromise = null;

// Expiry choice: 1, 3 or 7 days. The server validates the value again.
document.querySelectorAll(".seg[data-days]").forEach(btn => {
  btn.addEventListener("click", () => {
    expiryDays = parseInt(btn.dataset.days, 10);
    document.querySelectorAll(".seg[data-days]").forEach(b => {
      const on = b === btn;
      b.classList.toggle("active", on);
      b.setAttribute("aria-pressed", on ? "true" : "false");
    });
    if (window.AudioEngine) AudioEngine.sfx("click");
  });
});

const drop = $("drop"), fileInput = $("fileInput");
drop.addEventListener("click", () => fileInput.click());
["dragenter","dragover"].forEach(e => drop.addEventListener(e, ev => { ev.preventDefault(); drop.classList.add("over"); }));
["dragleave","drop"].forEach(e => drop.addEventListener(e, ev => { ev.preventDefault(); drop.classList.remove("over"); }));
drop.addEventListener("drop", ev => {
  const f = ev.dataTransfer.files && ev.dataTransfer.files[0];
  if (f) selectFile(f);
});
fileInput.addEventListener("change", () => { if (fileInput.files[0]) selectFile(fileInput.files[0]); });

function selectFile(f) {
  if (activeUpload) return;
  if (f.size > 10*1024*1024*1024) { toast("FILE TOO LARGE (>10 GB)"); return; }
  selectedFile = f;
  $("filePanel").style.display = "block";
  $("fileName").textContent = f.name;
  $("fileName").title = f.name;
  $("fileMeta").textContent = `${formatBytes(f.size)} · ready`;
  $("fileBar").style.width = "0%";
  $("filePct").textContent = "0%";
  $("speedLine").textContent = "-";
  $("uploadBtn").disabled = false;
  $("shareCard").style.display = "none";
}

function formatBytes(n) {
  if (n < 1024) return n + " B";
  const u = ["KB","MB","GB","TB"]; let i = -1;
  do { n/=1024; i++; } while (n>=1024 && i < u.length-1);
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
  } catch (e) {}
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

function hideQueuePanel() {
  $("queuePanel").style.display = "none";
  QueueUI.restoreTitle();
  if (QueueUI.refreshLaneStatus) QueueUI.refreshLaneStatus();
}

function showQueuePanel(rank, waiting, eta) {
  $("queuePanel").style.display = "block";
  $("queueRank").textContent = `QUEUE: you are #${rank} of ${waiting}`;
  $("queueEta").textContent = "estimate: " + QueueUI.fmtEta(eta);
  QueueUI.setRank(rank);
  if (QueueUI.refreshLaneStatus) QueueUI.refreshLaneStatus();
  const p = $("queuePanel");
  p.classList.remove("rank-pop");
  void p.offsetWidth;
  p.classList.add("rank-pop");
}

async function waitForUpload(ticketId) {
  if (!ticketId) return;
  return new Promise((resolve, reject) => {
    let lastRank = 0;
    queueWaitReject = reject;
    showQueuePanel(1, 1, null);
    queueCtl = QueueUI.poll(ticketId, {
      onStatus(st) {
        if (st.state === "active") {
          queueCtl = null;
          queueWaitReject = null;
          hideQueuePanel();
          currentQueueTicket = ticketId;
          $("cancelBtn").style.display = "inline-block";
          toast("YOUR TURN - starting");
          QueueUI.beepOnTurn();
          resolve();
          return;
        }
        if (st.state === "waiting") {
          const rank = st.position || 1;
          $("queueRank").textContent = `QUEUE: you are #${rank} of ${st.waiting + st.active}`;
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
        $("queueMsg").textContent = "reconnecting... keep this tab open.";
      },
      onExpired() {
        queueCtl = null;
        queueWaitReject = null;
        hideQueuePanel();
        reject(new Error("queue ticket expired"));
      },
    });
  });
}

function ensureUploadSlot(queue) {
  if (!queue || !queue.ticketId) return Promise.resolve();
  if (!slotPromise) {
    slotPromise = waitForUpload(queue.ticketId).finally(() => { slotPromise = null; });
  }
  return slotPromise;
}

async function startUpload() {
  if (activeUpload || !selectedFile) return;
  const controller = activeUpload = new AbortController();
  $("speedLine").textContent = "PREPARING";
  try {
    await startUploadInner(controller.signal);
  } catch (e) {
    if (controller.signal.aborted) { toast("CANCELLED"); return; }
    if (e && e.message === "queue ticket expired") {
      toast("QUEUE TICKET EXPIRED - TRY AGAIN");
      reset();
      return;
    }
    console.error("upload failed", e);
    toast("UPLOAD FAILED - CHECK CONNECTION");
  } finally {
    controller.abort();
    if (currentQueueTicket) {
      const ticket = currentQueueTicket;
      currentQueueTicket = null;
      const cleanup = new AbortController();
      const timer = setTimeout(() => cleanup.abort(), 5000);
      await fetch(`/api/queue/${encodeURIComponent(ticket)}`, {method:"DELETE",keepalive:true,signal:cleanup.signal}).catch(()=>{});
      clearTimeout(timer);
    }
    activeUpload = null;
    if ($("shareCard").style.display !== "block") {
      if ($("speedLine").textContent !== "CANCELLED") $("speedLine").textContent = "UPLOAD STOPPED";
      $("fileMeta").textContent = formatBytes(selectedFile.size);
      reset();
    }
  }
}

async function startUploadInner(signal) {
  $("uploadBtn").disabled = true;
  $("cancelBtn").style.display = "inline-block";
  const f = selectedFile;
  if (window.AudioEngine) AudioEngine.sfx("start");
  let uploadId = null, chunkSize = 4*1024*1024, totalParts = null, queue = null, compression = null;

  let raw = null;
  try { raw = localStorage.getItem("pendingUpload"); } catch (e) {}
  if (raw) {
    try {
      const p = JSON.parse(raw);
      if (p.name === f.name && p.size === f.size && p.lastModified === f.lastModified && p.type === f.type) {
        const sr = await QueueUI.request(`/api/uploads/${p.uploadId}`,{signal});
        if (sr.ok) {
          const s = sr.data;
          if (s.status === "uploading") {
            uploadId = p.uploadId; totalParts = s.totalParts; queue = s.queue || null;
            compression = s.compression || null;
            chunkSize = s.chunkSize || chunkSize;
          }
        }
      }
    } catch (e) {}
  }
  if (!uploadId) {
    let res = await QueueUI.request("/api/uploads", {method:"POST", signal, headers:{"Content-Type":"application/json"},
      body: JSON.stringify({name: f.name, size: f.size, mime: f.type || "application/octet-stream", expiryDays})});
    if (!res.ok) {
      const e = res.data;
      toast(((e.error && e.error.message) || "CREATE FAILED").toUpperCase());
      reset();
      return;
    }
    const info = res.data;
    uploadId = info.uploadId; chunkSize = info.chunkSize; totalParts = info.totalParts; queue = info.queue || null;
    compression = info.compression || null;
  }
  currentUpload = { uploadId, chunkSize, totalParts, file: f, compression };
  currentQueueTicket = queue && queue.ticketId ? queue.ticketId : null;
  if (queue && queue.state !== "active") {
    $("cancelBtn").style.display = "none";
    await waitForUpload(queue.ticketId);
  } else {
    $("cancelBtn").style.display = "inline-block";
  }
  if (signal.aborted) return;
  // A queue reservation alone is not resumable file data.
  try { localStorage.setItem("pendingUpload", JSON.stringify({uploadId, name: f.name, size: f.size, lastModified: f.lastModified, type: f.type})); } catch (e) {}
  await uploadAll(signal);
}

// Compression negotiation (see OPTIMIZATION_AND_BUGS.md §A).
// The server fixes one encoding per upload from the first part it receives and
// parts upload concurrently, so the choice is made exactly once, before any
// worker starts. Gzip is only used when the create/status response offers it,
// the browser supports CompressionStream, and a 64 KiB probe actually shrinks.
const GZIP_PROBE_BYTES = 64 * 1024;
const GZIP_MIN_RATIO = 0.9;
const PART_BODY_SLACK = 64 * 1024; // server caps compressed bodies at chunk + 64 KiB

function gzipSupported() {
  return typeof CompressionStream === "function" && typeof Response === "function";
}

async function gzipBytes(input) {
  // Independent gzip member per 4 MiB part. Response(...).arrayBuffer() drains
  // the compressed stream without any Node/browser-specific reader API.
  const stream = new Blob([input]).stream().pipeThrough(new CompressionStream("gzip"));
  return new Uint8Array(await new Response(stream).arrayBuffer());
}

async function shouldUseGzip(file) {
  if (!gzipSupported() || file.size === 0) return false;
  const probeLen = Math.min(file.size, GZIP_PROBE_BYTES);
  try {
    const head = new Uint8Array(await file.slice(0, probeLen).arrayBuffer());
    const gz = await gzipBytes(head);
    return gz.length < probeLen * GZIP_MIN_RATIO;
  } catch (e) {
    return false;
  }
}

async function gzipPart(rawBuf) {
  const gz = await gzipBytes(rawBuf);
  // Incompressible data can make gzip slightly larger than the source, but it
  // must stay inside the server's chunk + 64 KiB body cap.
  if (gz.byteLength > rawBuf.byteLength + PART_BODY_SLACK) {
    throw new Error("gzip body exceeds server limit");
  }
  return gz;
}

// XHR exposes upload progress; a fixed fetch timeout would kill slow but
// healthy parts. A stalled attempt is retried without cancelling its siblings.
function sendPart(url, headers, body, signal, onProgress) {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open('PUT', url);
    for (const [key,value] of Object.entries(headers)) xhr.setRequestHeader(key,value);
    let timer;
    const abort = () => xhr.abort();
    const refresh = () => {
      clearTimeout(timer);
      timer = setTimeout(abort, 45000);
    };
    xhr.upload.onprogress = event => {
      refresh();
      onProgress(Math.min(1, event.loaded / body.byteLength));
    };
    xhr.onload = () => resolve({status:xhr.status, ok:xhr.status>=200 && xhr.status<300, text:xhr.responseText});
    xhr.onerror = xhr.onabort = () => reject(new Error('PUT interrupted'));
    xhr.onloadend = () => {
      clearTimeout(timer);
      signal.removeEventListener('abort', abort);
    };
    if (signal.aborted) return reject(signal.reason);
    signal.addEventListener('abort', abort, {once:true});
    refresh();
    xhr.send(body);
  });
}

async function uploadAll(signal) {
  const u = currentUpload; const f = u.file;
  // get received parts
  const statusRes = await QueueUI.request(`/api/uploads/${u.uploadId}?peek=1`,{signal});
  const status = statusRes.data;
  const received = status.receivedParts || [];
  if (!statusRes.ok) throw new Error("cannot fetch upload status");
  const receivedSet = new Set(received);
  const total = u.totalParts;

  // Decide encoding once, before spawning workers. Mixed per-part encodings
  // would be rejected because the server locks the upload to the first part.
  let encoding = "raw";
  if (received.length > 0) {
    // Resume: match what the server already stored. Legacy status responses
    // have no partEncoding field, so assume raw.
    encoding = status.partEncoding === "gzip" ? "gzip" : "raw";
    if (encoding === "gzip" && !gzipSupported()) {
      toast("RESUME REQUIRES A GZIP-CAPABLE BROWSER");
      throw new Error("gzip resume unsupported");
    }
  } else {
    const offered = status.compression || u.compression;
    if (offered === "gzip" && await shouldUseGzip(f)) encoding = "gzip";
  }

  // build part list
  const parts = [];
  for (let n = 1; n <= total; n++) {
    if (receivedSet.has(n)) continue;
    const start = (n-1)*u.chunkSize;
    const end = Math.min(start + u.chunkSize, f.size);
    parts.push({n, start, end});
  }
  // upload with concurrency 3 (bounds in-flight raw + compressed buffers)
  const concurrency = 3;
  let idx = 0;
  const resumed = f.size - parts.reduce((sum, p) => sum + p.end - p.start, 0);
  let confirmed = resumed, doneCount = receivedSet.size, retries = 0;
  const pending = new Map();
  const startTime = performance.now();
  function render(finished = false) {
    if (signal.aborted) return;
    // Estimate logical bytes for gzip. Never count a retry twice or report
    // completion until the server has verified the entire upload.
    let bytes = confirmed;
    for (const value of pending.values()) bytes += value;
    const pct = finished ? 100 : Math.min(99, Math.floor(bytes * 100 / f.size));
    $("fileBar").style.width = pct + "%";
    $("filePct").textContent = pct + "%";
    if (!queueCtl) setProgressTitle(pct);
    const elapsed = Math.max(0.001, (performance.now() - startTime) / 1000);
    const speed = (bytes - resumed) / elapsed;
    const phase = finished ? "DONE" : doneCount === total ? "VERIFYING" :
      bytes >= f.size ? "WAITING FOR SERVER" : "UPLOADING";
    const eta = speed > 0 && bytes < f.size ? ` · ETA ${Math.ceil((f.size-bytes)/speed)}s` : "";
    $("fileMeta").textContent = `${formatBytes(f.size)} · ${formatBytes(Math.round(speed))}/s${eta}`;
    $("speedLine").textContent = `${phase} · part ${doneCount}/${total}` + (retries ? ` · retries ${retries}` : "");
  }
  render();
  async function worker() {
    while (idx < parts.length && !signal.aborted) {
      const p = parts[idx++];
      const blob = f.slice(p.start, p.end);
      const rawBuf = await blob.arrayBuffer();
      if (signal.aborted) return;
      // No client-side SHA-256: crypto.subtle is unavailable on plain LAN HTTP
      // (non-secure context). The server hashes every part itself.
      let body = rawBuf;
      const headers = {"Content-Type":"application/octet-stream"};
      if (encoding === "gzip") {
        body = await gzipPart(rawBuf);
        headers["X-Part-Encoding"] = "gzip";
      }
      let ok = false;
      for (let attempt = 0; attempt < 5 && !ok && !signal.aborted; attempt++) {
        if (currentQueueTicket) headers["X-Upload-Ticket"] = currentQueueTicket;
        if (attempt) {
          headers["X-Transfer-Retry"] = "1";
          retries++;
          render();
        }
        let r;
        try {
          r = await sendPart(`/api/uploads/${u.uploadId}/parts/${p.n}`, headers, body, signal, fraction => {
            pending.set(p.n, (p.end - p.start) * fraction);
            render();
          });
        } catch (e) { if (signal.aborted) return; }
        finally { pending.delete(p.n); }
        if (signal.aborted) return;
        if (r?.status === 202) {
          const info = JSON.parse(r.text);
          if (!signal.aborted && info.queue) await ensureUploadSlot(info.queue);
          continue;
        }
        if (r?.status === 409) throw new Error("upload conflict or expired ticket");
        ok = r?.status === 204;
        // A proxy may drop the response after the server committed the part.
        // Peek without acquiring a new ticket, including on the final attempt.
        if (!r || r.status === 408 || r.status >= 500) {
          const peek = await QueueUI.request(`/api/uploads/${u.uploadId}?peek=1`,
            {signal, cache:"no-store"}, 5000).catch(() => null);
          if (signal.aborted) return;
          ok = peek?.ok && peek.data.uploadId === u.uploadId &&
            peek.data.partEncoding === encoding && peek.data.receivedParts?.includes(p.n);
        }
        if (!ok) render();
        if (!ok && attempt < 4) await new Promise(res=>setTimeout(res, 500*2**attempt));
      }
      if (signal.aborted) return;
      if (!ok) throw new Error("PART " + p.n + " FAILED");
      confirmed += p.end - p.start;
      doneCount++;
      render();
    }
  }
  // Keep the rate and ETA current even between sparse progress events.
  const ticker = setInterval(() => render(), 1000);
  try {
    await Promise.all(Array.from({length: concurrency}, () => worker()));
  } finally {
    clearInterval(ticker);
  }
  if (signal.aborted) return;
  // complete
  const cres = await QueueUI.request(`/api/uploads/${u.uploadId}/complete`, {method:"POST",signal,headers:{"X-Upload-Ticket":currentQueueTicket || ""}},300000);
  if (cres.status !== 200) { toast(cres.data.error?.message||"COMPLETE FAILED"); return; }
  const cinfo = cres.data;
  render(true);
  currentQueueTicket = null;
  hideQueuePanel();
  forgetPending(u.uploadId);
  showShare(cinfo.downloadUrl, cinfo.expiresAt);
}

function showShare(url, expiresAt) {
  hideQueuePanel();
  $("shareCard").style.display = "block";
  $("shareUrl").textContent = url;
  if (expiresAt) startCountdown($("shareMeta"), expiresAt);
  else $("shareMeta").textContent = "expires in 7 days · single file";
  $("copyBtn").onclick = async () => {
    const ok = await copyText(url);
    toast(ok ? "COPIED" : "COPY FAILED - SELECT THE LINK");
    if (ok && window.AudioEngine) AudioEngine.sfx("copy");
  };
  $("resetBtn").onclick = () => {
    selectedFile=null; currentUpload=null; currentQueueTicket=null;
    $("filePanel").style.display="none"; $("shareCard").style.display="none";
    hideQueuePanel(); $("uploadBtn").disabled=true;
  };
  // QR
  const wrap = $("qrWrap"); wrap.innerHTML = "";
  try {
    const qr = qrcode(0, "M");
    qr.addData(url); qr.make();
    wrap.innerHTML = qr.createImgTag(4, 4);
    const img = wrap.querySelector("img"); if (img) { img.className = "qr"; img.style.imageRendering="pixelated"; }
  } catch (e) {}
  $("uploadBtn").disabled = true;
  $("cancelBtn").style.display = "none";
  if (window.AudioEngine) AudioEngine.sfx("success");
  toast("DONE");
}

function reset() { $("uploadBtn").disabled = !selectedFile; $("cancelBtn").style.display="none"; hideQueuePanel(); }

// init accent
if (window.initAccent) initAccent();
document.querySelectorAll(".accent-chip").forEach(el => {
  el.addEventListener("click", () => applyAccent(el.dataset.accent));
});

// volume + mute
const volSlider = document.getElementById("volSlider");
const muteBtn = document.getElementById("muteBtn");
function applyVolume() {
  let v = 0.3;
  try { v = parseFloat(localStorage.getItem("volume") || "0.3"); } catch (e) {}
  let muted = false;
  try { muted = localStorage.getItem("muted") === "1"; } catch (e) {}
  if (volSlider) volSlider.value = v;
  if (window.AudioEngine && AudioEngine.ctx) {
    if (AudioEngine.musicGain) AudioEngine.musicGain.gain.value = muted ? 0 : v;
    if (AudioEngine.sfxGain) AudioEngine.sfxGain.gain.value = muted ? 0 : Math.min(1, v*2);
    if (AudioEngine.audioEl) { AudioEngine.audioEl.volume = muted ? 0 : v; AudioEngine.audioEl.muted = muted; }
  }
  if (muteBtn) muteBtn.textContent = muted ? "MUTED" : "MUTE";
}
if (volSlider) volSlider.addEventListener("input", () => {
  const v = parseFloat(volSlider.value);
  try { localStorage.setItem("volume", v); } catch (e) {}
  applyVolume();
});
if (muteBtn) muteBtn.addEventListener("click", () => {
  let muted = false;
  try { muted = localStorage.getItem("muted") === "1"; } catch (e) {}
  try { localStorage.setItem("muted", muted ? "0" : "1"); } catch (e) {}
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
// hook into uploadAll progress: patch filePct update by overriding? We'll call in uploadAll via global.
window.setProgressTitle = setProgressTitle;

$("uploadBtn").addEventListener("click", startUpload);
function cancelUpload() {
  activeUpload?.abort();
  $("speedLine").textContent = "CANCELLED";
  if (queueCtl) queueCtl.stop();
  queueCtl = null;
  if (queueWaitReject) queueWaitReject(new Error("cancelled"));
  queueWaitReject = null;
  hideQueuePanel();
  $("cancelBtn").style.display = "none";
  toast("CANCELLED");
}
$("cancelBtn").addEventListener("click", cancelUpload);
$("queueCancel").addEventListener("click", cancelUpload);

window.addEventListener("pagehide", () => {
  if (!activeUpload) return;
  QueueUI.release(currentQueueTicket);
  currentQueueTicket = null;
  cancelUpload();
});

if (window.QueueUI) QueueUI.startLaneStatus($("laneStatus"));

function forgetPending(uploadId) {
  try {
    const pending = JSON.parse(localStorage.getItem("pendingUpload"));
    if (pending?.uploadId === uploadId) localStorage.removeItem("pendingUpload");
  } catch (e) {}
}

// A read-only probe must never reserve a slot on page load.
(async () => {
  try {
    const raw = localStorage.getItem("pendingUpload");
    if (!raw) return;
    const p = JSON.parse(raw);
    const r = await fetch(`/api/uploads/${p.uploadId}?peek=1`);
    if (!r.ok) {
      if (r.status === 404 || r.status === 410) forgetPending(p.uploadId);
      return;
    }
    const s = await r.json();
    if (selectedFile || activeUpload || localStorage.getItem("pendingUpload") !== raw) return;
    if (s.status !== "uploading" || !s.receivedParts?.length) { forgetPending(p.uploadId); return; }
    // rebuild a File? can't re-read file after refresh. Prompt user to reselect same file.
    toast("RESUME: RESELECT THE SAME FILE");
  } catch (e) {}
})();
