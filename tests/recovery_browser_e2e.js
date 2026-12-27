// Run against an isolated server with BASE set and Playwright installed.
const { chromium } = require("playwright");
const assert = require("node:assert/strict");
const crypto = require("node:crypto");
const base = process.env.BASE || "http://127.0.0.1:19143";
const hash = data => crypto.createHash("sha256").update(data).digest("hex");

async function lostAck(browser) {
  const page = await browser.newPage();
  await page.goto(base);
  const data = Buffer.concat([crypto.randomBytes(4*1024*1024), Buffer.alloc(1024*1024, 65)]);
  const first = page.waitForResponse(r=>r.url().endsWith('/parts/1') && r.status()===204);
  let attempts = 0;
  await page.route('**/parts/2', async route => {
    if (++attempts > 1) return route.continue();
    await first;
    const response = await route.fetch();
    assert.equal(response.status(),204);
    await route.abort('connectionreset');
  });
  await page.setInputFiles('#fileInput',{name:'lost-ack.bin',mimeType:'application/octet-stream',buffer:data});
  const created = page.waitForResponse(r=>r.url()===base+'/api/uploads');
  await page.click('#uploadBtn');
  const {uploadId} = await (await created).json();
  await page.locator('#shareCard').waitFor({timeout:12000});
  const state = await (await fetch(`${base}/api/uploads/${uploadId}?peek=1`)).json();
  assert.deepEqual(state.partEncodings,{'1':'raw','2':'gzip'});
  assert.equal(state.compressionStats.originalBytes,data.length);
  assert.match(await page.textContent('#compressionLine'),/RAW 1 · GZIP 1/);
  assert.equal(attempts,1,'already stored part retransmitted');
  assert.equal(await page.textContent('#filePct'),'100%');
  const result = await fetch(base+'/api/downloads/'+uploadId);
  assert.equal(hash(Buffer.from(await result.arrayBuffer())),hash(data));
  await page.close();
  console.log('lost ACK OK');
}

async function watchdog(browser) {
  const page = await browser.newPage();
  await page.addInitScript(() => {
    const timer = window.setTimeout;
    window.setTimeout = (fn, ms, ...args) => timer(fn, ms === 45000 || ms === 15000 ? 800 : ms, ...args);
    window.showSaveFilePicker = async () => (await navigator.storage.getDirectory()).getFileHandle('out',{create:true});
  });
  await page.goto(base);
  let attempts = 0;
  await page.route('**/parts/1', route => ++attempts === 1 ? undefined : route.continue());
  await page.setInputFiles('#fileInput',{name:'stall.bin',mimeType:'application/octet-stream',buffer:Buffer.alloc(1024)});
  const created = page.waitForResponse(r=>r.url()===base+'/api/uploads');
  await page.click('#uploadBtn');
  const {uploadId} = await (await created).json();
  await page.locator('#shareCard').waitFor({timeout:6000});
  assert.equal(attempts,2);
  await page.goto(base+'/d/'+uploadId);
  await page.route('**/downloads/*/queue',()=>{});
  await page.click('#dlBtn');
  await page.waitForFunction(()=>!document.querySelector('#dlBtn').disabled,null,{timeout:4000});
  assert.match(await page.textContent('#toast'),/FAILED|TIMEOUT/);
  await page.close();
  console.log('watchdog OK');
}

async function cancellation(browser) {
  const page = await browser.newPage();
  await page.goto(base);
  await page.evaluate(() => {
    const original = XMLHttpRequest.prototype.open;
    window.puts = window.aborts = 0;
    XMLHttpRequest.prototype.open = function(method,...args) {
      if (method === 'PUT') {
        puts++;
        this.addEventListener('abort',()=>aborts++);
      }
      return original.call(this,method,...args);
    };
  });
  const pending = [];
  await page.route("**/parts/*", route => pending.push(route));
  await page.setInputFiles("#fileInput", { name:"cancel.zip", mimeType:"application/zip", buffer:Buffer.alloc(10*1024*1024) });
  await page.click("#uploadBtn");
  await page.waitForFunction(() => puts === 3);
  await page.click("#cancelBtn");
  assert.equal(await page.textContent('#speedLine'),'CANCELLED');
  assert.equal(await page.evaluate(() => aborts), 3, "outstanding PUTs not aborted");
  await page.unroute("**/parts/*");
  await Promise.all(pending.map(r => r.abort().catch(()=>{})));
  let release;
  const gate = new Promise(resolve=>release=resolve);
  await page.route('**/complete', async route=>{await gate;await route.continue()});
  await page.click('#uploadBtn',{timeout:5000});
  await page.waitForFunction(()=>document.querySelector('#speedLine').textContent.includes('VERIFYING'));
  assert.equal(await page.textContent('#filePct'),'99%');
  release();
  await page.locator('#shareCard').waitFor();
  assert.equal(await page.textContent('#filePct'),'100%');
  await page.close();
}

async function recovery(browser) {
  const data = crypto.randomBytes(9*1024*1024+17);
  const creation = await fetch(base+"/api/uploads",{method:"POST", headers:{"Content-Type":"application/json"},
    body:JSON.stringify({name:"resume.bin",size:data.length,mime:"application/octet-stream",expiryDays:7})});
  assert.equal(creation.status,201);
  const {uploadId,chunkSize} = await creation.json();
  const url = base+"/api/uploads/"+uploadId;
  for(let i=0;i*chunkSize<data.length;i++) {
    assert.equal((await fetch(url+"/parts/"+(i+1), {method:"PUT",headers:{"Content-Type":"application/octet-stream"},
      body:data.subarray(i*chunkSize,(i+1)*chunkSize)})).status,204);
  }
  assert.equal((await fetch(url+"/complete",{method:"POST"})).status,200);
  for (const mode of process.env.CUT_PROXY ? ["proxy"] : ["boundary","middle","queued","200","416","wrongRange","corrupt","changed","disk"]) {
    const page = await browser.newPage();
    const before = await (await fetch(base+"/api/downloads/"+uploadId+"/info")).json();
    if (mode==="proxy") await page.setExtraHTTPHeaders({"X-Local-Test":"cut"});
    const cut = chunkSize+(mode==="boundary"?0:12345);
    await page.addInitScript(({cut,mode})=>{
      window.showSaveFilePicker = async () => (await navigator.storage.getDirectory()).getFileHandle("out",{create:true});
      if (mode==="disk") {
        FileSystemWritableFileStream.prototype.write = async () => {throw new DOMException("disk full","QuotaExceededError")};
      }
      const original = window.fetch;
      window.calls = [];
      window.fetch = async (url,opts) => {
        const res = await original(url,opts);
        if(!/\/api\/downloads\/[^/?]+$/.test(new URL(url,location.href).pathname)) return res;
        const headers = new Headers(opts?.headers);
        calls.push([headers.get("Range"),headers.get("If-Range")]);
        if(mode==="proxy") return res;
        if (res.status===202) {
          await original(`/api/queue/${window.holder}`,{method:"DELETE"});
          return res;
        }
        const bytes = new Uint8Array(await res.arrayBuffer());
        if(calls.length===1) {
          if(mode==="queued") {
            const reserved=await original(url.split("?")[0]+"/queue",{method:"POST"});
            window.holder=(await reserved.json()).ticketId;
          }
          let sent=false;
          return new Response(new ReadableStream({pull(c){
            if(sent) return c.error(new TypeError("connection reset"));
            c.enqueue(bytes.slice(0,cut)); sent=true;
          }}),res);
        }
        const h = new Headers(res.headers);
        if(mode==="wrongRange") h.set("Content-Range","bytes 0-1/2");
        if(mode==="changed") h.set("ETag",'"changed"');
        if(mode==="corrupt") bytes[0]^=1;
        return new Response(bytes,{headers:h,status:Number(mode)||res.status});
      };
    },{cut,mode});
    await page.goto(base+"/d/"+uploadId);
    await page.click("#dlBtn");
    await page.waitForFunction(()=>!document.querySelector("#dlBtn").disabled);
    const result = await page.evaluate(async()=>{
      const file=await (await showSaveFilePicker()).getFile();
      const digest=await crypto.subtle.digest("SHA-256",await file.arrayBuffer());
      return {calls,size:file.size,hash:Array.from(new Uint8Array(digest),b=>b.toString(16).padStart(2,"0")).join("")};
    });
    if (mode==="disk") {
      assert.deepEqual(result.calls,[[null,null]],"a failed write must not advance the offset or trigger a network retry");
    } else if(mode==="proxy") {
      assert.equal(result.calls.length,2);
      assert.match(result.calls[1][0],/^bytes=[1-9]\d*-$/);
      assert.equal(result.calls[1][1],`"${hash(data)}"`);
      console.log(result.calls[1][0]);
    } else {
      const resume = [`bytes=${cut}-`,`"${hash(data)}"`];
      assert.deepEqual(result.calls,mode==="queued" ? [[null,null],resume,resume] : [[null,null],resume],mode);
    }
    if(["middle","boundary","queued","proxy"].includes(mode)) assert.equal(result.hash,hash(data),mode);
    else assert.equal(result.size,0,mode);
    console.log(mode,"OK",result.size);
    const after = await (await fetch(base+"/api/downloads/"+uploadId+"/info")).json();
    assert.equal(after.downloads,before.downloads+1,"one logical download per click");
    await page.close();
  }
}

(async()=>{
  const browser=await chromium.launch({headless:process.env.PW_HEADLESS==="true"});
  try {
    if(!process.argv[2] || process.argv[2]==='ack') await lostAck(browser);
    if(process.argv[2]==='ack') return;
    if(!process.argv[2] || process.argv[2]==='watchdog') await watchdog(browser);
    if(process.argv[2]==='watchdog') return;
    if(process.argv[2]!=="cancel") await recovery(browser);
    if(process.argv[2]!=="resume") await cancellation(browser);
    console.log("PASS");
  } finally {await browser.close();}
})().catch(e=>{console.error(e);process.exitCode=1;});
