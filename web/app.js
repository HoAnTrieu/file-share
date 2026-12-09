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
let cancelled = false;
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
  if (f.size > 10*1024*1024*1024) { toast("FILE TOO LARGE (>10 GB)"); return; }
  selectedFile = f;
  $("filePanel").style.display = "block";
  $("fileName").textContent = f.name;
  $("fileMeta").textContent = `${formatBytes(f.size)} · ready`;
  $("fileBar").style.width = "0%";
  $("filePct").textContent = "0%";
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
  try {
    await startUploadInner();
  } catch (e) {
    if (e && e.message === "cancelled") return;
    if (e && e.message === "queue ticket expired") {
      toast("QUEUE TICKET EXPIRED - TRY AGAIN");
      reset();
      return;
    }
    console.error("upload failed", e);
    toast("UPLOAD FAILED - CHECK CONNECTION");
    cancelled = true;
    $("uploadBtn").disabled = !selectedFile;
    $("cancelBtn").style.display = "none";
  }
}

async function startUploadInner() {
  if (!selectedFile) return;
  cancelled = false;
  $("uploadBtn").disabled = true;
  $("cancelBtn").style.display = "inline-block";
  const f = selectedFile;
  if (window.AudioEngine) AudioEngine.sfx("start");
  let uploadId = null, chunkSize = 4*1024*1024, totalParts = null, queue = null;

  const raw = localStorage.getItem("pendingUpload");
  if (raw) {
    try {
      const p = JSON.parse(raw);
      if (p.name === f.name && p.size === f.size) {
        const sr = await fetch(`/api/uploads/${p.uploadId}`);
        if (sr.ok) {
          const s = await sr.json();
          if (s.status === "uploading") { uploadId = p.uploadId; totalParts = s.totalParts; queue = s.queue || null; }
        }
      }
    } catch (e) {}
  }
  if (!uploadId) {
    let res = await fetch("/api/uploads", {method:"POST", headers:{"Content-Type":"application/json"},
      body: JSON.stringify({name: f.name, size: f.size, mime: f.type || "application/octet-stream", expiryDays})});
    if (!res.ok) {
      const e = await res.json().catch(()=>({}));
      toast(((e.error && e.error.message) || "CREATE FAILED").toUpperCase());
      reset();
      return;
    }
    const info = await res.json();
    uploadId = info.uploadId; chunkSize = info.chunkSize; totalParts = info.totalParts; queue = info.queue || null;
  } else {
    const sr = await fetch(`/api/uploads/${uploadId}`);
    if (sr.ok) { const s = await sr.json(); totalParts = s.totalParts; queue = s.queue || queue; }
  }
  currentUpload = { uploadId, chunkSize, totalParts, file: f };
  currentQueueTicket = queue && queue.ticketId ? queue.ticketId : null;
  localStorage.setItem("pendingUpload", JSON.stringify({uploadId, name: f.name, size: f.size}));
  if (queue && queue.state !== "active") {
    $("cancelBtn").style.display = "none";
    await waitForUpload(queue.ticketId);
  } else {
    $("cancelBtn").style.display = "inline-block";
  }
  await uploadAll();
}

async function uploadAll() {
  const u = currentUpload; const f = u.file;
  // get received parts
  let statusRes = await fetch(`/api/uploads/${u.uploadId}`);
  let received = [];
  if (statusRes.ok) { const s = await statusRes.json(); received = s.receivedParts || []; }
  const receivedSet = new Set(received);
  const total = u.totalParts;
  // build part list
  const parts = [];
  for (let n = 1; n <= total; n++) {
    if (receivedSet.has(n)) continue;
    const start = (n-1)*u.chunkSize;
    const end = Math.min(start + u.chunkSize, f.size);
    parts.push({n, start, end});
  }
  // upload with concurrency 3
  const concurrency = 3;
  let idx = 0;
  let uploadedBytes = received.length * u.chunkSize;
  // approximate already
  let doneCount = received.length;
  const startTime = Date.now();
  async function worker() {
    while (idx < parts.length && !cancelled) {
      const p = parts[idx++];
      const blob = f.slice(p.start, p.end);
      const buf = await blob.arrayBuffer();
      // No client-side SHA-256: crypto.subtle is unavailable on plain LAN HTTP
      // (non-secure context). The server hashes every part itself.
      let ok = false;
      for (let attempt = 0; attempt < 5 && !ok && !cancelled; attempt++) {
        try {
          const r = await fetch(`/api/uploads/${u.uploadId}/parts/${p.n}`, {
            method: "PUT", headers: {"Content-Type":"application/octet-stream"},
            body: buf
          });
          if (r.status === 202) {
            const info = await r.json().catch(()=>({}));
            if (info.queue) await ensureUploadSlot(info.queue);
            continue;
          }
          if (r.ok || r.status === 204) { ok = true; }
          else { await new Promise(res=>setTimeout(res, 500*Math.pow(2,attempt))); }
        } catch (e) { await new Promise(res=>setTimeout(res, 500*Math.pow(2,attempt))); }
      }
      if (!ok) { toast("PART " + p.n + " FAILED"); cancelled = true; return; }
      uploadedBytes += (p.end - p.start);
      doneCount++;
      const pct = Math.min(100, Math.round((doneCount / total) * 100));
      $("fileBar").style.width = pct + "%";
      $("filePct").textContent = pct + "%";
      if (window.setProgressTitle) setProgressTitle(pct);
      const elapsed = (Date.now() - startTime) / 1000;
      const speed = uploadedBytes / Math.max(1, elapsed);
      const remaining = f.size - uploadedBytes;
      const eta = speed > 0 ? Math.round(remaining / speed) : 0;
      $("fileMeta").textContent = `${formatBytes(f.size)} · ${formatBytes(speed)}/s · ETA ${eta}s`;
      $("speedLine").textContent = `part ${doneCount}/${total}`;
    }
  }
  await Promise.all(Array.from({length: concurrency}, () => worker()));
  if (cancelled) { toast("CANCELLED"); $("uploadBtn").disabled = false; $("cancelBtn").style.display="none"; return; }
  // complete
  const cres = await fetch(`/api/uploads/${u.uploadId}/complete`, {method:"POST"});
  if (!cres.ok) { const e = await cres.json().catch(()=>({})); toast((e.error&&e.error.message)||"COMPLETE FAILED"); $("uploadBtn").disabled=false; $("cancelBtn").style.display="none"; return; }
  const cinfo = await cres.json();
  currentQueueTicket = null;
  hideQueuePanel();
  localStorage.removeItem("pendingUpload");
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
$("cancelBtn").addEventListener("click", () => {
  cancelled = true;
  if (currentQueueTicket) {
    fetch(`/api/queue/${encodeURIComponent(currentQueueTicket)}`, {method:"DELETE"}).catch(()=>{});
    currentQueueTicket = null;
  }
  hideQueuePanel();
});

$("queueCancel").addEventListener("click", () => {
  cancelled = true;
  if (queueCtl) queueCtl.cancel();
  queueCtl = null;
  if (queueWaitReject) queueWaitReject(new Error("cancelled"));
  queueWaitReject = null;
  currentQueueTicket = null;
  hideQueuePanel();
  $("uploadBtn").disabled = !selectedFile;
  $("cancelBtn").style.display = "none";
  toast("CANCELLED");
});

if (window.QueueUI) QueueUI.startLaneStatus($("laneStatus"));

// Resume on load
(async () => {
  const raw = localStorage.getItem("pendingUpload");
  if (!raw) return;
  try {
    const p = JSON.parse(raw);
    const r = await fetch(`/api/uploads/${p.uploadId}`);
    if (!r.ok) { localStorage.removeItem("pendingUpload"); return; }
    const s = await r.json();
    if (s.status === "ready") { localStorage.removeItem("pendingUpload"); return; }
    // rebuild a File? can't re-read file after refresh. Prompt user to reselect same file.
    toast("RESUME: RESELECT THE SAME FILE");
  } catch (e) {}
})();
