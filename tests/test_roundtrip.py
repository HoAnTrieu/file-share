import hashlib, json, os, urllib.request, urllib.error

BASE="http://127.0.0.1:18080"
def sha256_file(p):
    h=hashlib.sha256()
    with open(p,'rb') as f:
        for chunk in iter(lambda:f.read(65536),b''): h.update(chunk)
    return h.hexdigest()

# create 5MB file
size=5*1024*1024
with open("t5.bin","wb") as f: f.write(os.urandom(size))
orig=sha256_file("t5.bin")
print("orig",orig)

# create session
req=urllib.request.Request(BASE+"/api/uploads", data=json.dumps({"name":"t5.bin","size":size,"mime":"application/octet-stream","expiryDays":7}).encode(), headers={"Content-Type":"application/json"}, method="POST")
sess=json.load(urllib.request.urlopen(req))
print("session",sess)
uid=sess["uploadId"]; cs=sess["chunkSize"]; tp=sess["totalParts"]

# upload parts
with open("t5.bin","rb") as f:
    for n in range(1,tp+1):
        f.seek((n-1)*cs)
        chunk=f.read(cs)
        csum=hashlib.sha256(chunk).hexdigest()
        r=urllib.request.Request(f"{BASE}/api/uploads/{uid}/parts/{n}", data=chunk, headers={"Content-Type":"application/octet-stream","X-Checksum":csum}, method="PUT")
        with urllib.request.urlopen(r) as resp:
            print("part",n,resp.status)

# complete
req=urllib.request.Request(f"{BASE}/api/uploads/{uid}/complete", data=b"", method="POST")
comp=json.load(urllib.request.urlopen(req))
print("complete",comp)

# download
with urllib.request.urlopen(f"{BASE}/api/downloads/{uid}") as resp:
    with open("t5_dl.bin","wb") as f: 
        while True:
            b=resp.read(65536)
            if not b: break
            f.write(b)
print("dl sha", sha256_file("t5_dl.bin"))
print("MATCH" if sha256_file("t5_dl.bin")==orig else "MISMATCH")
