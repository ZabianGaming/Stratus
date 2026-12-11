#!/usr/bin/env bash
# LIVE R08 proxy: apply identical remote changes and count directory-change notifications seen
# (a) under the official client's P:\pCloud Sync Test\phase0-live\<dir>, and
# (b) under a CFAPI sync root of the forked engine mapped to the same kind of remote folder.
# Sandbox only. Usage: bash poc/live/notify_compare.sh <bin-dir> <fixtures-dir>
set -u
BIN="$1"; FIX="$2"; R="$BIN/rclone.exe"; OD="$BIN/rclone-ondemand.exe"
C="$LOCALAPPDATA/PcloudSync/sandbox/rclone.conf"; HERE="$(cd "$(dirname "$0")" && pwd)"
mkdir -p "$FIX"
changes() {  # $1 = remote dir; 20 creates, then 20 modifications, then 10 deletes, paced
  for i in $(seq 1 20); do echo "v1 $i" | "$R" --config "$C" rcat "$1/n$i.txt"; done
  sleep 5
  for i in $(seq 1 20); do echo "v2 $i" | "$R" --config "$C" rcat "$1/n$i.txt"; done
  sleep 5
  for i in $(seq 1 10); do "$R" --config "$C" deletefile "$1/n$i.txt"; done
}
# (a) official client view
"$R" --config "$C" mkdir pcs-sandbox:phase0-live/notify-official
sleep 20
python -I "$HERE/notify_count.py" 'P:\pCloud Sync Test' 150 &
W=$!; sleep 2; changes pcs-sandbox:phase0-live/notify-official; wait $W
# (b) CFAPI engine view
"$R" --config "$C" mkdir pcs-sandbox:phase0-live/notify-cfapi
"$OD" --config "$C" ondemand pcs-sandbox:phase0-live/notify-cfapi "$FIX/root" --state-dir "$FIX/state" \
  --poll-interval 30s --no-shell --log-file "$FIX/od.log" &
sleep 10
python -I "$HERE/notify_count.py" "$(cygpath -w "$FIX/root")" 150 &
W=$!; sleep 2; changes pcs-sandbox:phase0-live/notify-cfapi; wait $W
echo "CFAPI root files at end: $(ls "$FIX/root" | wc -l) (expect 10)"
taskkill //F //IM rclone-ondemand.exe >/dev/null 2>&1; sleep 1
"$OD" ondemand unregister "$(cygpath -w "$FIX/root")" --state-dir "$(cygpath -w "$FIX/state")" --force 2>&1 | tail -1
