// Run against an isolated MAX_UPLOADS=1 server with BASE set.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');
const base = process.env.BASE;
const status = async () => (await (await fetch(base+'/api/queue/status')).json()).upload;

(async () => {
  const browser = await chromium.launch({headless:false});
  const holder = await (await fetch(base+'/api/uploads', {method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({name:'holder.bin',size:10,mime:'application/octet-stream',expiryDays:7})})).json();
  const release = () => fetch(base+'/api/queue/'+holder.queue.ticketId,{method:'DELETE'});
  try {
    assert.equal(holder.queue.state,'active');
    async function join(name,rank) {
      const page=await browser.newPage();
      await page.goto(base);
      await page.setInputFiles('#fileInput',{name,mimeType:'application/octet-stream',buffer:Buffer.alloc(1024)});
      await page.click('#uploadBtn');
      await page.waitForFunction(n=>document.title.startsWith(`[#${n}]`),rank);
      return page;
    }
    const b=await join('b.bin',2);
    const c=await join('c.bin',3);
    await b.reload();
    await b.waitForFunction(()=>document.querySelector('#laneStatus').textContent.includes('busy'));
    const state=await status();
    console.log('after reload',state,'toast:',await b.textContent('#toast'));
    assert.equal(state.waiting,1,'reloaded B still queued');
    assert.doesNotMatch(await b.textContent('#toast'),/RESELECT/);
    await c.waitForFunction(()=>document.title.startsWith('[#2]'),null,{timeout:6000});
    const d=await join('d.bin',3);
    await d.click('#queueCancel');
    await d.waitForFunction(()=>!document.querySelector('#uploadBtn').disabled);
    await d.reload();
    await d.waitForFunction(()=>document.querySelector('#laneStatus').textContent.includes('busy'));
    assert.doesNotMatch(await d.textContent('#toast'),/RESELECT/);
    const e=await join('e.bin',3);
    await e.close();
    await c.waitForFunction(async()=> (await (await fetch('/api/queue/status')).json()).upload.waiting===1,null,{timeout:4000,polling:200});
    await release();
    await c.locator('#shareCard').waitFor({timeout:8000});
    assert.deepEqual(await status(),{active:0,waiting:0,capacity:1});
    console.log('Reload, cancel, close, promotion OK');
    const link=await c.textContent('#shareUrl');
    const id=link.split('/').pop();
    const reservation=await (await fetch(`${base}/api/downloads/${id}/queue`,{method:'POST'})).json();
    try {
      await c.goto(link);
      await c.evaluate(()=>{window.showSaveFilePicker=undefined});
      await c.click('#dlBtn');
      await c.locator('#queuePanel').waitFor();
      await c.reload();
      await c.waitForFunction(async()=> (await (await fetch('/api/queue/status')).json()).download.waiting===0,null,{timeout:4000,polling:200});
      assert.equal((await (await fetch(base+'/api/queue/status')).json()).download.active,1);
      console.log('Download reload released only waiter');
    } finally {await fetch(base+'/api/queue/'+reservation.ticketId,{method:'DELETE'});}

    // Leave one raw and one gzip part on disk before refreshing.
    const partial=await browser.newPage();
    await partial.goto(base);
    await partial.route('**/parts/3',()=>{});
    const file={name:'partial.bin',mimeType:'application/octet-stream',buffer:Buffer.concat([
      require('node:crypto').randomBytes(4*1024*1024),Buffer.alloc(6*1024*1024)])};
    await partial.setInputFiles('#fileInput',file);
    await partial.click('#uploadBtn');
    await partial.waitForFunction(()=>document.querySelector('#filePct').textContent==='80%' && document.querySelector('#speedLine').textContent.includes('2/3'),null,{timeout:8000});
    assert.match(await partial.textContent('#compressionLine'),/RAW 1 · GZIP 1/);
    await partial.reload();
    await partial.getByText('RESUME: RESELECT THE SAME FILE',{exact:true}).waitFor();
    await partial.waitForFunction(async()=> (await (await fetch('/api/queue/status')).json()).upload.active===0,null,{timeout:4000,polling:200});
    assert.equal((await status()).waiting,0);
    const puts=[];
    await partial.unroute('**/parts/3');
    partial.on('request',r=>{if(r.method()==='PUT') puts.push(new URL(r.url()).pathname.split('/').pop())});
    await partial.setInputFiles('#fileInput',file);
    await partial.evaluate(()=>{
      const p=JSON.parse(localStorage.getItem('pendingUpload'));
      const picker=document.querySelector('#fileInput');
      const dt=new DataTransfer();
      dt.items.add(new File([picker.files[0]],p.name,{type:p.type,lastModified:p.lastModified}));
      picker.files=dt.files;
      picker.dispatchEvent(new Event('change'));
    });
    await partial.click('#uploadBtn');
    await partial.locator('#shareCard').waitFor({timeout:8000});
    assert.deepEqual(puts,['3']);
    assert.match(await partial.textContent('#compressionLine'),/RAW 1 · GZIP 2/);
    const resumedID=(await partial.textContent('#shareUrl')).split('/').pop();
    assert.ok(Buffer.from(await (await fetch(`${base}/api/downloads/${resumedID}`)).arrayBuffer()).equals(file.buffer));
    console.log('Partial upload preserved without holding a slot');
  } finally {await release();await browser.close();}
})().catch(e=>{console.error(e);process.exitCode=1});
