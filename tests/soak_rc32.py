"""Windows + WSL: isolated loopback workload, no production URL or volume."""
import argparse
import concurrent.futures
import csv
import datetime
import hashlib
import os
import pathlib
import subprocess
import time

import requests

IMAGE = 'hoantrieu/file-transfer-exe:2.0.0-rc.3.2'
DOCKER = ['wsl', '-d', 'Ubuntu-22.04', 'docker']
BASE = 'http://127.0.0.1:19152/api/'


def transfer(data):
    start = time.monotonic()
    r = requests.post(BASE+'uploads', json=dict(name='soak.bin', size=len(data),
                      mime='application/octet-stream', expiryDays=1), timeout=15)
    r.raise_for_status()
    meta = r.json()
    uid, chunk = meta['uploadId'], meta['chunkSize']
    url = BASE+'uploads/'+uid

    def put(i):
        res = requests.put(url+'/parts/'+str(i+1), data=data[i*chunk:(i+1)*chunk],
                           headers={'X-Upload-Ticket': meta['queue']['ticketId']}, timeout=60)
        if res.status_code != 204:
            raise RuntimeError('PUT '+str(res.status_code))

    with concurrent.futures.ThreadPoolExecutor(3) as pool:
        list(pool.map(put, range(meta['totalParts'])))
    requests.post(url+'/complete', timeout=60).raise_for_status()
    mid = time.monotonic()
    result = requests.get(BASE+'downloads/'+uid, timeout=60)
    end = time.monotonic()
    result.raise_for_status()
    digest = hashlib.sha256(result.content).hexdigest()
    if digest != hashlib.sha256(data).hexdigest():
        raise RuntimeError('checksum mismatch')
    return round((mid-start)*1000, 2), round((end-mid)*1000, 2), digest


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--smoke', action='store_true')
    parser.add_argument('output', type=pathlib.Path)
    args = parser.parse_args()
    args.output.mkdir(parents=True, exist_ok=False)
    name = 'transfer-rc32-soak-'+str(os.getpid())
    server = subprocess.Popen(DOCKER+['run','--rm','--name',name,'--memory','256m',
                              '-p','127.0.0.1:19152:18080',IMAGE])
    try:
        for _ in range(30):
            if server.poll() is not None:
                raise RuntimeError('container stopped')
            try:
                health = requests.get(BASE+'healthz', timeout=2).json()
                if health['version'] == '2.0.0-rc.3.2':
                    break
            except requests.ConnectionError:
                pass
            time.sleep(1)
        else:
            raise RuntimeError('not ready')
        subprocess.run(DOCKER+['exec',name,'/transfer','--healthcheck'], check=True)
        data = os.urandom(16*1024*1024)
        start = time.monotonic()
        with (args.output/'samples.csv').open('x', newline='') as f:
            writer = csv.writer(f)
            writer.writerow(['utc','elapsed_s','MiB','up_ms','down_ms','sha256'])
            for i in range(1 if args.smoke else 481):
                if server.poll() is not None:
                    raise RuntimeError('container stopped')
                elapsed = time.monotonic()-start
                if elapsed > i*900+120:
                    raise RuntimeError('sampling gap')
                row = [datetime.datetime.now(datetime.timezone.utc).isoformat(),round(elapsed,2),16,*transfer(data)]
                writer.writerow(row)
                f.flush()
                with (args.output/'dashboard.log').open('ab') as log:
                    log.write((row[0]+'\n').encode())
                    subprocess.run(DOCKER+['exec',name,'/transfer','--dashboard-once'],stdout=log,check=True,timeout=15)
                print(i, row[:5], flush=True)
                if not args.smoke and i < 480:
                    time.sleep(max(0,start+(i+1)*900-time.monotonic()))
    finally:
        subprocess.run(DOCKER+['stop',name], timeout=25)


if __name__ == '__main__':
    main()
