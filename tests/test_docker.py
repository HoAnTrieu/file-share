import json, urllib.request, subprocess, time

BASE="http://127.0.0.1:18080"
def main():
    data=b"hello"
    req=urllib.request.Request(BASE+"/api/uploads", data=json.dumps({"name":"p.txt","size":len(data),"mime":"text/plain","expiryDays":7}).encode(), headers={"Content-Type":"application/json"}, method="POST")
    sess=json.load(urllib.request.urlopen(req))
    uid=sess["uploadId"]
    import hashlib
    csum=hashlib.sha256(data).hexdigest()
    r=urllib.request.Request(f"{BASE}/api/uploads/{uid}/parts/1", data=data, headers={"Content-Type":"application/octet-stream","X-Checksum":csum}, method="PUT")
    urllib.request.urlopen(r).read()
    urllib.request.urlopen(urllib.request.Request(f"{BASE}/api/uploads/{uid}/complete", data=b"", method="POST")).read()
    info=json.load(urllib.request.urlopen(f"{BASE}/api/downloads/{uid}/info"))
    print("before restart downloads info OK:", info["name"])
    # save uid to file
    open("/tmp/uid.txt","w").write(uid)

if __name__=="__main__":
    main()
