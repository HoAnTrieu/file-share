import hashlib, json, os, time, urllib.request

BASE="http://127.0.0.1:18080"
size=1024*1024*1024
# generate 1GB
with open("t1g.bin","wb") as f:
    # write in 1MB blocks of zeros-ish (random would be slow; use os.urandom 1MB repeated hashed? use deterministic)
    block=os.urandom(1024*1024)
    for i in range(1024):
        f.write(block)
orig=hashlib.sha256()
with open("t1g.bin","rb") as f:
    for chunk in iter(lambda:f.read(65536),b''): orig.update(chunk)
orig=orig.hexdigest()
print("orig",orig)

t0=time.time()
req=urllib.request.Request(BASE+"/api/uploads", data=json.dumps({"name":"t1g.bin","size":size,"mime":"application/octet-stream","expiryDays":7}).encode(), headers={"Content-Type":"application/json"}, method="POST")
sess=json.load(urllib.request.urlopen(req))
uid=sess["uploadId"]; cs=sess["chunkSize"]; tp=sess["totalParts"]
print("parts",tp,"chunk",cs)

with open("t1g.bin","rb") as f:
    for n in range(1,tp+1):
        f.seek((n-1)*cs)
        chunk=f.read(cs)
        csum=hashlib.sha256(chunk).hexdigest()
        r=urllib.request.Request(f"{BASE}/api/uploads/{uid}/parts/{n}", data=chunk, headers={"Content-Type":"application/octet-stream","X-Checksum":csum}, method="PUT")
        urllib.request.urlopen(r).read()
        if n%50==0: print("uploaded",n,"/",tp)
urllib.request.urlopen(urllib.request.Request(f"{BASE}/api/uploads/{uid}/complete", data=b"", method="POST")).read()
print("upload done in", round(time.time()-t0,1),"s")

t1=time.time()
h=hashlib.sha256()
with urllib.request.urlopen(f"{BASE}/api/downloads/{uid}") as resp:
    while True:
        b=resp.read(65536)
        if not b: break
        h.update(b)
print("download done in", round(time.time()-t1,1),"s")
print("MATCH" if h.hexdigest()==orig else "MISMATCH")
