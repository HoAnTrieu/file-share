const $ = (id) => document.getElementById(id);
const toast = (msg) => { const t=$("toast"); t.textContent=msg; t.style.display="block"; clearTimeout(toast._t); toast._t=setTimeout(()=>t.style.display="none",2000); };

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

async function load() {
  const r = await fetch(`/api/downloads/${id}/info`);
  if (!r.ok) {
    const e = await r.json().catch(()=>({}));
    const code = e.error && e.error.code;
    const isExpired = code === "expired";
    setDownloadState(isExpired ? "expired" : "notfound");
    $("statusLine").textContent = "";
    $("infoPanel").style.display = "none";
    $("downloadArea").innerHTML = `
      <div class="err-page">
        <div class="code">${isExpired ? "EXPIRED" : "404"}</div>
        <div class="msg">${isExpired ? "This link has expired." : "File not found."}</div>
        <div class="msg" style="margin-top:8px">Ask the sender for a new link.</div>
      </div>`;
    return;
  }
  const info = await r.json();
  setDownloadState("idle");
  $("statusLine").textContent = "Ready to download.";
  const area = $("downloadArea");
  area.innerHTML = `
    <div class="panel">
      <div style="font-size:18px; margin-bottom:4px">${escapeHtml(info.name)}</div>
      <div class="muted">${formatBytes(info.size)} · <span id="expLeft" class="countdown">-</span></div>
      <div class="muted">${info.downloadLimit>0 ? (info.downloadLimit-info.downloads)+" downloads remaining" : "unlimited downloads"}</div>
    </div>
    <div class="row" style="margin-top:16px">
      <button class="btn" id="dlBtn">[ DOWNLOAD ]</button>
    </div>
    <div class="panel" id="dlProgress" style="display:none">
      <div class="bar" id="dlProgressBar" role="progressbar" aria-label="Download progress" aria-valuemin="0" aria-valuemax="100" aria-valuenow="0"><span id="dlBar" style="width:0%"></span></div>
      <div class="muted" id="dlMeta" style="margin-top:6px">-</div>
    </div>`;
  startCountdown($("expLeft"), info.expiresAt);
  $("dlBtn").addEventListener("click", () => downloadFile(info));
}

function formatBytes(n){ if(n<1024) return n+" B"; const u=["KB","MB","GB","TB"]; let i=-1; do{n/=1024;i++;}while(n>=1024 && i<u.length-1); return n.toFixed(1)+" "+u[i]; }
function escapeHtml(s){ return String(s).replace(/[&<>"']/g,c=>({"&":"&amp;","<":"&lt;",">":"&gt;","\"":"&quot;","'":"&#39;"}[c])); }

let queueCtl = null;
let queueWaitReject = null;

function hideQueuePanel() {
  $("queuePanel").style.display = "none";
  QueueUI.restoreTitle();
  if (QueueUI.refreshLaneStatus) QueueUI.refreshLaneStatus();
}

function showQueuePanel(rank, waiting, eta) {
  $("queuePanel").style.display = "block";
  $("queueRank").textContent = `Waiting for your turn, #${rank}`;
  $("queueEta").textContent = "estimate: " + QueueUI.fmtEta(eta);
  QueueUI.setRank(rank);
  if (QueueUI.refreshLaneStatus) QueueUI.refreshLaneStatus();
  const p = $("queuePanel");
  p.classList.remove("rank-pop");
  void p.offsetWidth;
  p.classList.add("rank-pop");
}

async function waitForDownload(ticketId) {
  if (!ticketId) return;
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
        activeQueueTicket = null;
        setDownloadState("idle");
        hideQueuePanel();
        reject(new Error("queue ticket expired"));
      },
    });
  });
}

async function acquireDownload() {
  const r = await fetch(`/api/downloads/${id}/queue`, {method:"POST"});
  if (r.status === 503) { toast("QUEUE FULL - TRY LATER"); return null; }
  if (!r.ok) { toast("DOWNLOAD FAILED"); return null; }
  const st = await r.json();
  activeQueueTicket = st.ticketId || activeQueueTicket;
  if (st.state !== "active") {
    await waitForDownload(st.ticketId);
  } else {
    setDownloadState("downloading");
  }
  return st;
}

async function downloadFile(info) {
  const btn = $("dlBtn");
  btn.disabled = true;
  setDownloadState("downloading");
  const url = `/api/downloads/${id}`;

  try {
    const queued = await acquireDownload();
    if (!queued) {
      activeQueueTicket = null;
      setDownloadState("idle");
      btn.disabled = false;
      return;
    }
  } catch (e) {
    activeQueueTicket = null;
    setDownloadState("idle");
    if (e && e.message === "cancelled") { btn.disabled = false; return; }
    if (e && e.message === "queue ticket expired") {
      toast("QUEUE TICKET EXPIRED - CLICK DOWNLOAD TO REJOIN");
    } else {
      toast("DOWNLOAD FAILED");
    }
    btn.disabled = false;
    return;
  }

  // Stream to disk where the File System Access API exists (Chrome/Edge on
  // localhost or HTTPS). Keeps RAM flat for multi-GB files and gives real
  // progress. Other browsers fall back to their native downloader below.
  try {
    if (window.showSaveFilePicker) {
      let writable = null;
      try {
        const handle = await window.showSaveFilePicker({ suggestedName: info.name });
        writable = await handle.createWritable();
        let res = await fetch(url);
        if (res.status === 202) {
          const q = await res.json().catch(()=>({}));
          if (q.ticketId) {
            await waitForDownload(q.ticketId);
            res = await fetch(url);
          }
        }
        if (!res.ok || !res.body) throw new Error("download failed");
        $("dlProgress").style.display = "block";
        const reader = res.body.getReader();
        let received = 0;
        const start = Date.now();
        while (true) {
          const { done, value } = await reader.read();
          if (done) break;
          await writable.write(value);
          received += value.length;
          const pct = Math.min(100, Math.round(received / info.size * 100));
          $("dlBar").style.width = pct + "%";
          $("dlProgressBar").setAttribute("aria-valuenow", String(pct));
          const speed = received / Math.max(0.001, (Date.now() - start) / 1000);
          $("dlMeta").textContent = `${formatBytes(received)}/${formatBytes(info.size)} · ${formatBytes(speed)}/s`;
        }
        if (received !== info.size) throw new Error("incomplete download");
        await writable.close();
        writable = null;
        toast("SAVED");
        $("dlProgress").style.display = "none";
        btn.disabled = false;
        activeQueueTicket = null;
        setDownloadState("done");
        return;
      } catch (e) {
        if (writable) await writable.abort().catch(()=>{});
        $("dlProgress").style.display = "none";
        activeQueueTicket = null;
        setDownloadState("idle");
        btn.disabled = false;
        toast(e && e.name === "AbortError" ? "DOWNLOAD CANCELLED" : "DOWNLOAD FAILED - TRY AGAIN");
        return;
      }
    }
  } catch (e) {
    activeQueueTicket = null;
    setDownloadState("idle");
    btn.disabled = false;
    toast("DOWNLOAD FAILED - TRY AGAIN");
    return;
  }

  const a = document.createElement("a");
  a.href = url;
  a.download = info.name;
  document.body.appendChild(a);
  a.click();
  a.remove();
  toast("DOWNLOAD STARTED");
  setTimeout(() => {
    btn.disabled = false;
    activeQueueTicket = null;
    setDownloadState("done");
  }, 3000);
}

$("queueCancel").addEventListener("click", () => {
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
});

if (window.QueueUI) QueueUI.startLaneStatus($("laneStatus"));

load();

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
