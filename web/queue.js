// Shared queue UI helpers: polling, ETA text, page title, lane status.
(function () {
  const BASE_TITLE = document.title;
  let titled = false;

  function fmtEta(sec) {
    if (sec === null || sec === undefined || isNaN(Number(sec))) return "calculating...";
    const mins = Math.max(1, Math.ceil(Number(sec) / 60));
    return `~${mins} min (estimate)`;
  }

  function setRank(rank) {
    if (rank && rank > 0) {
      document.title = `[#${rank}] ${BASE_TITLE}`;
      titled = true;
    } else if (titled) {
      document.title = BASE_TITLE;
      titled = false;
    }
  }

  function restoreTitle() {
    document.title = BASE_TITLE;
    titled = false;
  }

  function beepOnTurn() {
    if (!document.hidden) return;
    let muted = false;
    try { muted = localStorage.getItem("muted") === "1"; } catch (e) {}
    let vol = 0.3;
    try { vol = parseFloat(localStorage.getItem("volume") || "0.3"); } catch (e) {}
    if (!muted && vol > 0 && window.AudioEngine) AudioEngine.sfx("turn");
  }

  function release(ticketId) {
    if (!ticketId) return;
    return fetch(`/api/queue/${encodeURIComponent(ticketId)}`, {
      method: "DELETE", keepalive: true
    }).catch(() => {}); // Server lease handles unreachable clients.
  }

  // poll(ticket, {onStatus, onError, onExpired}) -> {stop, cancel}
  function poll(ticketId, handlers) {
    let stopped = false;
    let timer = null;
    let request;

    async function tick() {
      if (stopped) return;
      request = new AbortController();
      const timeout = setTimeout(() => request.abort(), 6000);
      try {
        const r = await fetch(`/api/queue/${encodeURIComponent(ticketId)}`, { cache: "no-store", signal:request.signal });
        if (r.status === 410) {
          const j = await r.json().catch(() => ({}));
          if (stopped) return;
          stopped = true;
          if (handlers.onExpired) handlers.onExpired(j);
          return;
        }
        if (!r.ok) throw new Error("poll failed");
        const st = await r.json();
        if (stopped) return;
        if (handlers.onStatus) handlers.onStatus(st);
        if (st.state === "active") {
          stopped = true;
          return;
        }
      } catch (e) {
        if (!stopped && handlers.onError) handlers.onError(e);
      } finally {
        clearTimeout(timeout);
      }
      if (!stopped) timer = setTimeout(tick, 2500);
    }

    tick();
    return {
      stop() {
        stopped = true;
        request?.abort();
        if (timer) clearTimeout(timer);
        timer = null;
      },
      cancel() {
        this.stop();
        return release(ticketId);
      },
    };
  }

  let laneEl = null;

  async function updateLaneStatus(el) {
    if (!el) return;
    try {
      const r = await fetch("/api/queue/status", { cache: "no-store" });
      if (!r.ok) throw new Error("status");
      const d = await r.json();
      const lane = (name, l) => {
        let s = name + ": ";
        if (l.active > 0) s += "busy";
        else if (l.waiting > 0) s += "waiting";
        else s += "free";
        if (l.waiting > 0) s += `, ${l.waiting} waiting`;
        return s;
      };
      el.textContent = lane("UPLOAD", d.upload) + " | " + lane("DOWNLOAD", d.download);
    } catch (e) {
      el.textContent = "UPLOAD: ? | DOWNLOAD: ?";
    }
  }

  function refreshLaneStatus() {
    if (laneEl) updateLaneStatus(laneEl);
  }

  function startLaneStatus(el) {
    laneEl = el;
    if (!el) return;
    updateLaneStatus(el);
    setInterval(() => updateLaneStatus(el), 3000);
  }

  // Bound both headers and JSON reads; never apply this to a file stream.
  async function request(url, options = {}, timeout = 15000) {
    const controller = new AbortController();
    const abort = () => controller.abort();
    const timer = setTimeout(() => controller.abort(new DOMException('Request timed out','TimeoutError')), timeout);
    const parent = options.signal;
    if (parent?.aborted) abort();
    else parent?.addEventListener('abort', abort, {once:true});
    try {
      const response = await fetch(url, {...options, signal:controller.signal});
      const data = await response.json();
      return {ok:response.ok, status:response.status, data};
    } finally {
      clearTimeout(timer);
      parent?.removeEventListener('abort', abort);
    }
  }

  window.QueueUI = { request, fmtEta, setRank, restoreTitle, beepOnTurn, poll, release, startLaneStatus, refreshLaneStatus };
})();
