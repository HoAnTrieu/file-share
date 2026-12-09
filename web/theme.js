// UI accent color (background stays near-black always)
const ACCENT_PRESETS = {
  green:   {accent:"#39ff14", accent2:"#00ff41", fg:"#b6ffb6", dim:"#5fa85f"},
  amber:   {accent:"#ffb000", accent2:"#ffcc33", fg:"#ffe0a3", dim:"#b8860b"},
  cyan:    {accent:"#00e5ff", accent2:"#66f0ff", fg:"#b3f0ff", dim:"#00838f"},
  magenta: {accent:"#ff2bd6", accent2:"#ff6fe6", fg:"#ffc2f0", dim:"#a0006b"},
  white:   {accent:"#e6e6e6", accent2:"#ffffff", fg:"#f0f0f0", dim:"#888888"},
};

function applyAccent(nameOrHex) {
  let vals = ACCENT_PRESETS[nameOrHex];
  if (!vals) {
    // custom hex
    vals = {accent: nameOrHex, accent2: nameOrHex, fg: nameOrHex, dim: nameOrHex};
  }
  const r = document.documentElement;
  r.style.setProperty("--accent", vals.accent);
  r.style.setProperty("--accent-2", vals.accent2);
  r.style.setProperty("--accent-glow", vals.accent + "55");
  r.style.setProperty("--fg", vals.fg);
  r.style.setProperty("--fg-dim", vals.dim);
  try { localStorage.setItem("accent", nameOrHex); } catch (e) {}
  // Keep the custom color input in sync with preset changes.
  const ci = document.getElementById("customAccent");
  if (ci && /^#[0-9a-f]{6}$/i.test(vals.accent)) ci.value = vals.accent;
  // update chips
  document.querySelectorAll(".accent-chip").forEach(el => {
    const on = el.dataset.accent === nameOrHex;
    el.classList.toggle("active", on);
    el.setAttribute("aria-pressed", on ? "true" : "false");
  });
}

function initAccent() {
  let saved = "green";
  try { saved = localStorage.getItem("accent") || "green"; } catch (e) {}
  applyAccent(saved);
  // custom input
  const ci = document.getElementById("customAccent");
  if (ci) {
    ci.addEventListener("input", () => applyAccent(ci.value));
  }
  // keyboard access for the chip swatches
  document.querySelectorAll(".accent-chip").forEach(el => {
    el.addEventListener("keydown", (e) => {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        applyAccent(el.dataset.accent);
      }
    });
  });
}

function humanLeft(sec) {
  if (sec <= 0) return "expired";
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = Math.floor(sec % 60);
  if (d > 0) return `${d}d ${h}h ${m}m`;
  if (h > 0) return `${h}h ${m}m ${s}s`;
  return `${m}m ${s}s`;
}

function startCountdown(el, expiresAt) {
  if (!el) return;
  clearInterval(el._countdown);
  const tick = () => {
    const left = expiresAt - Date.now() / 1000;
    el.textContent = "expires in " + humanLeft(left);
    if (left <= 0) clearInterval(el._countdown);
  };
  tick();
  el._countdown = setInterval(tick, 1000);
}

window.applyAccent = applyAccent;
window.initAccent = initAccent;
window.ACCENT_PRESETS = ACCENT_PRESETS;
window.startCountdown = startCountdown;
