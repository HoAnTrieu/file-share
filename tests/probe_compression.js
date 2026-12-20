// Inject once into a fresh benchmark page. No changes to rc.4 assets.
window.installProbe = function (mode) {
  const threshold = {raw: 0, auto: 0, p1: 1, p5: 5, p10: 10}[mode];
  if (threshold === undefined || window.metrics || !gzipSupported()) throw Error("invalid probe");
  const encode = encodePart, gzip = gzipPart, send = sendPart;
  const m = window.metrics = {full: 0, probes: 0, put_bytes: 0, events: []};
  const now = () => performance.now();
  function record(kind, start, bytes) {
    m.events.push({kind, start, ms: now() - start, bytes});
  }
  gzipPart = async function (buf) {
    const start = now();
    m.full++;
    const output = await gzip(buf);
    record("gzip", start, output.byteLength);
    return output;
  };
  encodePart = async function (buf, policy) {
    if (policy !== "auto") throw Error("expected AUTO server");
    const n = buf.byteLength;
    if (mode === "raw") return encode(buf, "off");
    if (threshold && n > 65536) {
      const start = now();
      const sample = new Uint8Array(65536);
      sample.set(new Uint8Array(buf, 0, 16384));
      sample.set(new Uint8Array(buf, Math.floor(n / 2) - 16384, 32768), 16384);
      sample.set(new Uint8Array(buf, n - 16384, 16384), 49152);
      const size = (await gzipBytes(sample)).byteLength;
      m.probes++;
      record("probe", start, size);
      if (100 * size > (100 - threshold) * sample.length) return encode(buf, "off");
    }
    return encode(buf, "auto");
  };
  sendPart = async function (url, headers, body, ...rest) {
    const start = now();
    m.put_bytes += body.byteLength;
    try {
      return await send(url, headers, body, ...rest);
    } finally {
      record("put", start, body.byteLength);
    }
  };
  const button = document.getElementById("uploadBtn");
  if (!button) return;
  button.addEventListener("click", () => { m.start = now(); }, {capture:true, once:true});
  const card = document.getElementById("shareCard");
  new MutationObserver(() => {
    if (card.style.display === "block" && !m.end) m.end = now();
  }).observe(card, {attributes:true, attributeFilter:["style"]});
};
