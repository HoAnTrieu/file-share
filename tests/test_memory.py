import hashlib, json, os, subprocess, time, urllib.request, psutil

EXE="./transfer.exe"
DATA="./data_mem"
import shutil
if os.path.exists(DATA): shutil.rmtree(DATA)
os.makedirs(DATA)
proc = subprocess.Popen([EXE, "--data", DATA, "--listen", "127.0.0.1:18092"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
time.sleep(2)
BASE="http://127.0.0.1:18092"
size=256*1024*1024
with open("tm.bin","wb") as f: f.write(os.urandom(size))
p=psutil.Process(proc.pid)
peak=0
req=urllib.request.Request(BASE+"/api/uploads", data=json.dumps({"name":"tm.bin","size":size,"mime":"application/octet-stream","expiryDays":7}).encode(), headers={"Content-Type":"application/json"}, method="POST")
sess=json.load(urllib.request.urlopen(req))
uid=sess["uploadId"]; cs=sess["chunkSize"]; tp=sess["totalParts"]
with open("tm.bin","rb") as f:
    for n in range(1,tp+1):
        f.seek((n-1)*cs); chunk=f.read(cs)
        csum=hashlib.sha256(chunk).hexdigest()
        r=urllib.request.Request(f"{BASE}/api/uploads/{uid}/parts/{n}", data=chunk, headers={"Content-Type":"application/octet-stream","X-Checksum":csum}, method="PUT")
        urllib.request.urlopen(r).read()
        mem=p.memory_info().rss/1024/1024
        if mem>peak: peak=mem
        if n%10==0: print(f"part {n}/{tp} rss={mem:.1f}MB")
# complete
urllib.request.urlopen(urllib.request.Request(f"{BASE}/api/uploads/{uid}/complete", data=b"", method="POST")).read()
print("completed")
print(f"peak RSS during upload: {peak:.1f} MB")
proc.kill()
# download memory
proc2 = subprocess.Popen([EXE, "--data", DATA, "--listen", "127.0.0.1:18092"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
time.sleep(2)
peak2=0
p2=psutil.Process(proc2.pid)
with urllib.request.urlopen(f"{BASE}/api/downloads/{uid}") as resp:
    while True:
        b=resp.read(65536)
        if not b: break
        mem=p2.memory_info().rss/1024/1024
        if mem>peak2: peak2=mem
print(f"peak RSS during download: {peak2:.1f} MB")
proc2.kill()
