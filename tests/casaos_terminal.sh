#!/bin/sh
# Isolated container only. No host bind mounts, host port published, or production data.
set -eu
volume=$(docker volume create)
cid=''
cleanup() {
    if [ -n "$cid" ]; then docker rm -f "$cid" >/dev/null; fi
    docker volume rm "$volume" >/dev/null
}
trap cleanup EXIT
cid=$(docker run -d --memory 256m --memory-swap 256m --pids-limit 256 --read-only --security-opt=no-new-privileges \
    --cap-drop ALL -v "$volume:/data" "${1:?supply an image}")
ready() {
    for i in $(seq 1 30); do
        if docker exec "$cid" /transfer -healthcheck >/dev/null 2>&1; then return 0; fi
        sleep 1
    done
    docker logs "$cid" >&2
    return 1
}
ready
docker exec "$cid" /bin/sh -ec '
    test "$(id -u):$(id -g)" = 65532:65532
    test "$(cat /proc/1/comm)" = transfer
    touch /data/check
    if touch /check 2>/dev/null; then exit 1; fi
    ls /data && du -s /data && df /data
'
docker exec "$cid" status | grep TRANSFER.EXE
# Use a pseudo-terminal for the interactive viewer and interrupt only that exec.
output=$(docker exec -t -e TERM=xterm "$cid" sh -ec 'dashboard & pid=$!; sleep 2; kill -TERM "$pid"; wait "$pid"')
printf '%s\n' "$output" | grep TRANSFER.EXE
docker exec "$cid" /transfer -healthcheck
docker restart "$cid" >/dev/null
ready
docker exec "$cid" /bin/sh -c 'test -f /data/check'
docker exec "$cid" status | grep -q 'e2ee-v1'
docker exec "$cid" status | grep -q 'TRANSFER.EXE'
echo 'CasaOS rc.5 shell, shortcuts, restart persistence OK'
