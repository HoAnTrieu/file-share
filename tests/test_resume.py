import hashlib, json, os, urllib.request

BASE="http://127.0.0.1:18080"
size=5*1024*1024
with open("t5b.bin","wb") as f: f.write(os.urandom(size))
orig=hashlib.sha256(open("t5b.bin","rb").read()).hexdigest()

req=urllib.request.Request(BASE+"/api/uploads", data=json.dumps({"name":"t5b.bin","size":size,"mime":"application/octet-stream","expiryDays":7}).encode(), headers={"Content-Type":"application/json"}, method="POST")
sess=json.load(urllib.request.urlopen(req))
uid=sess["uploadId"]; cs=sess["chunkSize"]; tp=sess["totalParts"]

# upload only part 1
with open("t5b.bin","rb") as f:
    f.seek(0); chunk=f.read(cs)
    csum=hashlib.sha256(chunk).hexdigest()
    r=urllib.request.Request(f"{BASE}/api/uploads/{uid}/parts/1", data=chunk, headers={"Content-Type":"application/octet-stream","X-Checksum":csum}, method="PUT")
    urllib.request.urlopen(r).read()
print("uploaded part1 only")

# "resume": fetch status, upload missing
st=json.load(urllib.request.urlopen(f"{BASE}/api/uploads/{uid}"))
print("received before resume:", st["receivedParts"])
received=set(st["receivedParts"])
with open("t5b.bin","rb") as f:
    for n in range(1,tp+1):
        if n in received: 
            print("skip part",n); continue
        f.seek((n-1)*cs); chunk=f.read(cs)
        csum=hashlib.sha256(chunk).hexdigest()
        r=urllib.request.Request(f"{BASE}/api/uploads/{uid}/parts/{n}", data=chunk, headers={"Content-Type":"application/octet-stream","X-Checksum":csum}, method="PUT")
        urllib.request.urlopen(r).read()
        print("uploaded part",n)

urllib.request.urlopen(urllib.request.Request(f"{BASE}/api/uploads/{uid}/complete", data=b"", method="POST")).read()
# download
with urllib.request.urlopen(f"{BASE}/api/downloads/{uid}") as resp:
    data=resp.read()
open("t5b_dl.bin","wb").write(data)
print("MATCH" if hashlib.sha256(data).hexdigest()==orig else "MISMATCH")
