#!/bin/sh
# Run as root on the benchmark host. Supply the DataVolumeId stack output.
set -eu

volume_id=${1:?Usage: mount-data.sh vol-ID [--initialize]}
initialize=${2:-}
case "$volume_id" in vol-*) ;; *) exit 2 ;; esac

serial=$(printf '%s' "$volume_id" | tr -d '-')
device=$(lsblk -dnpo PATH,SERIAL,TYPE | awk -v s="$serial" '$2 == s && $3 == "disk" {print $1}')
if [ ! -b "$device" ] || [ "$(lsblk -nr -o NAME "$device" | wc -l)" -ne 1 ]; then
    echo "Expected one unpartitioned disk matching the stack's volume ID" >&2
    exit 1
fi

target=/srv/transfer-data
if findmnt -rn -S "$device" -o TARGET | grep -vx "$target"; then
    echo "Refusing to use a disk already mounted elsewhere" >&2
    exit 1
fi

signatures=$(wipefs --noheadings --output TYPE "$device")
if [ -z "$signatures" ]; then
    [ "$initialize" = --initialize ] || { echo "Blank disk: explicit --initialize required" >&2; exit 1; }
    mkfs.xfs -L transfer "$device"
fi
[ "$(blkid -s TYPE -o value "$device")" = xfs ]
[ "$(blkid -s LABEL -o value "$device")" = transfer ]
uuid=$(blkid -s UUID -o value "$device")

mkdir -p "$target"
entry=$(awk -v target="$target" '$2 == target {print $1}' /etc/fstab)
if [ -n "$entry" ] && [ "$entry" != "UUID=$uuid" ]; then
    echo "Existing fstab entry points to another disk" >&2
    exit 1
fi
if ! mountpoint -q "$target"; then
    [ -z "$(ls -A "$target")" ] || { echo "Mount point is not empty" >&2; exit 1; }
    mount -t xfs -o nodev,nosuid UUID="$uuid" "$target"
fi
[ "$(findmnt -nr -M "$target" -o UUID)" = "$uuid" ]
if [ -z "$entry" ]; then
    printf 'UUID=%s %s xfs defaults,nofail,nodev,nosuid 0 0\n' "$uuid" "$target" >> /etc/fstab
fi
systemctl daemon-reload
install -d -m 0700 -o 65532 -g 65532 "$target/data"
findmnt -M "$target" -o SOURCE,FSTYPE,OPTIONS,TARGET
stat -c 'App data directory: %n uid:gid %u:%g permissions %a' "$target/data"
