import hashlib, json, os, subprocess, time, urllib.request, urllib.error

EXE="./transfer.exe"
DATA="./data_expiry"
import shutil
if os.path.exists(DATA): shutil.rmtree(DATA)
os.makedirs(DATA)
proc = subprocess.Popen([EXE, "--data", DATA, "--listen", "127.0.0.1:18091", "--short-expiry-seconds", "2"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
time.sleep(2)
BASE="http://127.0.0.1:18091"
size=1024
with open("te.bin","wb") as f: f.write(os.urandom(size))
req=urllib.request.Request(BASE+"/api/uploads", data=json.dumps({"name":"te.bin","size":size,"mime":"application/octet-stream","expiryDays":7}).encode(), headers={"Content-Type":"application/json"}, method="POST")
sess=json.load(urllib.request.urlopen(req))
uid=sess["uploadId"]; cs=sess["chunkSize"]; tp=sess["totalParts"]
with open("te.bin","rb") as f:
    chunk=f.read(cs)
    csum=hashlib.sha256(chunk).hexdigest()
    r=urllib.request.Request(f"{BASE}/api/uploads/{uid}/parts/1", data=chunk, headers={"Content-Type":"application/octet-stream","X-Checksum":csum}, method="PUT")
    urllib.request.urlopen(r).read()
urllib.request.urlopen(urllib.request.Request(f"{BASE}/api/uploads/{uid}/complete", data=b"", method="POST")).read()
print("created, waiting for expiry...")
time.sleep(3)
try:
    urllib.request.urlopen(f"{BASE}/api/downloads/{uid}")
    print("FAIL: still accessible")
except urllib.error.HTTPError as e:
    print("expired status:", e.code)
# data deleted?
print("blob dir exists:", os.path.exists(os.path.join(DATA,"blobs",uid)))
proc.kill()
