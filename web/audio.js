// 8-bit audio engine (Web Audio). Procedural, no external files.
const AudioEngine = {
  ctx: null, musicGain: null, sfxGain: null, timer: null, step: 0, enabled: false, audioEl: null,
  isMuted() {
    try { return localStorage.getItem("muted") !== "0"; } catch (e) { return true; }
  },
  init() {
    if (this.ctx) return;
    const AC = window.AudioContext || window.webkitAudioContext;
    if (!AC) return;
    this.ctx = new AC();
    const muted = this.isMuted();
    this.musicGain = this.ctx.createGain(); this.musicGain.gain.value = muted ? 0 : 0.05; this.musicGain.connect(this.ctx.destination);
    this.sfxGain = this.ctx.createGain(); this.sfxGain.gain.value = muted ? 0 : 0.12; this.sfxGain.connect(this.ctx.destination);
  },
  ensure() { if (!this.ctx) this.init(); if (this.ctx && this.ctx.state === "suspended") this.ctx.resume(); },
  playTone(freq, dur, type, gain, vol) {
    if (!this.ctx) return;
    const o = this.ctx.createOscillator(); const g = this.ctx.createGain();
    o.type = type || "square"; o.frequency.value = freq;
    g.gain.setValueAtTime(0.0001, this.ctx.currentTime);
    g.gain.exponentialRampToValueAtTime(Math.max(0.0001, vol || 0.3), this.ctx.currentTime + 0.01);
    g.gain.exponentialRampToValueAtTime(0.0001, this.ctx.currentTime + dur);
    o.connect(g); g.connect(gain);
    o.start(); o.stop(this.ctx.currentTime + dur + 0.05);
  },
  sfx(name) {
    this.ensure();
    if (!this.ctx) return;
    switch (name) {
      case "click": this.playTone(880, 0.05, "square", this.sfxGain, 0.25); break;
      case "copy": this.playTone(660, 0.06, "square", this.sfxGain, 0.3); setTimeout(()=>this.playTone(990,0.08,"square",this.sfxGain,0.3),70); break;
      case "success": [523,659,784].forEach((f,i)=>setTimeout(()=>this.playTone(f,0.12,"square",this.sfxGain,0.3),i*90)); break;
      case "error": this.playTone(180, 0.15, "sawtooth", this.sfxGain, 0.3); break;
      case "start": this.playTone(440, 0.08, "square", this.sfxGain, 0.25); break;
      case "turn": this.playTone(660, 0.08, "square", this.sfxGain, 0.3); setTimeout(()=>this.playTone(990,0.12,"square",this.sfxGain,0.3),100); break;
    }
  },
  startMusic() {
    this.ensure();
    if (this.timer || this.audioEl) return;
    this.enabled = true;
    let v = 0.3;
    try { v = parseFloat(localStorage.getItem("volume") || "0.3"); } catch (e) {}
    const muted = this.isMuted();
    if (this.musicGain) this.musicGain.gain.value = muted ? 0 : v;
    if (this.sfxGain) this.sfxGain.gain.value = muted ? 0 : Math.min(1, v*2);
    // try an optional pre-rendered track first
    const test = new Audio("/assets/bg.mp3");
    test.preload = "auto";
    const onCanPlay = () => {
      test.loop = true; test.muted = this.isMuted(); test.volume = v;
      test.play().catch(()=>{ this.startProcedural(); });
      this.audioEl = test;
    };
    const onErr = () => { this.startProcedural(); };
    test.addEventListener("canplaythrough", onCanPlay, {once:true});
    test.addEventListener("error", onErr, {once:true});
    setTimeout(() => { if (!this.audioEl && !this.timer) this.startProcedural(); }, 1500);
  },
  startProcedural() {
    if (this.timer) return;
    this.step = 0;
    const ms = 60000 / (92 * 4);
    this.timer = setInterval(() => this.tick(), ms);
  },
  stopMusic() {
    if (this.timer) { clearInterval(this.timer); this.timer = null; }
    if (this.audioEl) { this.audioEl.pause(); this.audioEl = null; }
    this.enabled = false;
  },
  toggleMusic() {
    if (this.timer) this.stopMusic(); else this.startMusic();
    this.sfx("click");
  },
  tick() {
    if (!this.ctx) return;
    const t = this.ctx.currentTime;
    const bar = Math.floor(this.step / 16) % 8;
    const roots = [82.41, 82.41, 98.0, 98.0, 73.42, 73.42, 82.41, 82.41];
    const root = roots[bar];
    // bass on beats
    if (this.step % 16 === 0 || this.step % 16 === 8) {
      this.playTone(root, 0.16, "square", this.musicGain, 0.45);
    }
    // arpeggio (minor pentatonic)
    const scale = [0, 3, 7, 10, 12, 15, 19, 22];
    const ni = this.step % scale.length;
    const freq = (root * 2) * Math.pow(2, scale[ni] / 12);
    this.playTone(freq, 0.07, "square", this.musicGain, 0.22);
    // sparse lead
    if (this.step % 32 === 0) {
      this.playTone(root * 4, 0.22, "triangle", this.musicGain, 0.18);
    }
    // data beep
    if (this.step % 64 === 13) {
      this.playTone(1100 + (this.step % 7) * 80, 0.04, "square", this.musicGain, 0.12);
    }
    // subtle glitch texture occasionally
    if (this.step % 128 === 97) {
      this.playTone(40 + Math.random() * 60, 0.03, "sawtooth", this.musicGain, 0.08);
    }
    this.step++;
  }
};

// auto-start on first user gesture
let autoStarted = false;
function autoStart() {
  if (autoStarted) return;
  autoStarted = true;
  AudioEngine.startMusic();
  document.removeEventListener("click", autoStart);
  document.removeEventListener("keydown", autoStart);
}
document.addEventListener("click", autoStart);
document.addEventListener("keydown", autoStart);

window.AudioEngine = AudioEngine;
