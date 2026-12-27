"""Run under Linux/WSL with a local Docker daemon: rc4_restart.py IMAGE."""
from contextlib import contextmanager
import gzip
import hashlib
import json
import subprocess
import sys
import time
from urllib.request import Request, urlopen


def docker(*args):
    return subprocess.check_output(['docker', *args], text=True).strip()


@contextmanager
def server(volume, image, mode):
    cid = docker('run', '-d', '--read-only', '--security-opt=no-new-privileges',
                 '--memory', '256m', '-p', '127.0.0.1::18080', '-v', volume + ':/data',
                 '-e', 'COMPRESS=' + mode, '-e', 'MAX_UPLOADS=4', image)
    try:
        for _ in range(30):
            state = json.loads(docker('inspect', cid))[0]
            if state['State']['Health']['Status'] == 'healthy':
                break
            time.sleep(1)
        else:
            raise RuntimeError('container did not become healthy')
        assert state['HostConfig']['Memory'] == 256 * 1024**2
        yield 'http://' + docker('port', cid, '18080/tcp')
        assert docker('inspect', '-f', '{{.State.OOMKilled}} {{.RestartCount}}', cid) == 'false 0'
        docker('exec', cid, '/transfer', '-healthcheck')
    finally:
        docker('rm', '-f', cid)


def send(url, number, data, encoding, ticket):
    body = gzip.compress(data) if encoding == 'gzip' else data
    headers = {'X-Part-Encoding': encoding, 'X-Upload-Ticket': ticket}
    with urlopen(Request(f'{url}/parts/{number}', body, headers, method='PUT'), timeout=30) as res:
        assert res.status == 204


def check(image, volume):
    chunk = 4 * 1024**2
    data = b'A' * chunk + b'B' * chunk + b'end'
    sessions = {}
    with server(volume, image, 'auto') as base:
        for encodings in [('raw', 'raw'), ('gzip', 'gzip'), ('raw', 'gzip')]:
            payload = json.dumps(dict(name='restart.bin', size=len(data), expiryDays=1)).encode()
            with urlopen(base + '/api/uploads', payload, timeout=10) as res:
                session = json.load(res)
            uid = session['uploadId']
            sessions[uid] = encodings
            for i, enc in enumerate(encodings):
                send(base + '/api/uploads/' + uid, i+1, data[i*chunk:(i+1)*chunk], enc,
                     session['queue']['ticketId'])
    with server(volume, image, 'force') as base:
        for uid, encodings in sessions.items():
            url = base + '/api/uploads/' + uid
            with urlopen(url, timeout=10) as res:
                state = json.load(res)
            assert state['compressionMode'] == 'auto' and state['receivedParts'] == [1, 2]
            assert state['partEncodings'] == dict(zip(['1', '2'], encodings))
            ticket = state['queue']['ticketId']
            send(url, 3, data[2*chunk:], encodings[0], ticket)
            with urlopen(Request(url+'/complete', b'', {'X-Upload-Ticket': ticket}), timeout=30) as res:
                assert json.load(res)['compressionStats']['originalBytes'] == len(data)
            download = base + '/api/downloads/' + uid
            with urlopen(download, timeout=30) as res:
                assert hashlib.sha256(res.read()).digest() == hashlib.sha256(data).digest()
            with urlopen(Request(download, headers={'Range': f'bytes={chunk-1}-{chunk}'}), timeout=10) as res:
                assert res.status == 206 and res.read() == b'AB'
            print(encodings, 'resume, SHA-256, Range OK')


if __name__ == '__main__':
    volume = docker('volume', 'create')
    try:
        check(sys.argv[1], volume)
    finally:
        docker('volume', 'rm', volume)
