"""LIVE R06 (sandbox only): createfolder atomicity with unique names, and revision retention.

Run: python -I -u poc/live/live_lease_revisions.py <fixtures-dir> [trials]
"""
import json, sys, threading, time, uuid
from pathlib import Path

sys.path.insert(0, str(Path(__file__).parent))
import sandbox as sb  # noqa: E402

FIX = Path(sys.argv[1]); FIX.mkdir(parents=True, exist_ok=True)
TRIALS, THREADS = (int(sys.argv[2]) if len(sys.argv) > 2 else 25), 4
base = sb.folder_id("phase0-live")
sb.rclone("mkdir", sb.REMOTE + "phase0-live/leases")
leases = sb.folder_id("phase0-live/leases")

per_trial, created = [], []
for t in range(TRIALS):
    name = f"lease-{uuid.uuid4().hex[:12]}"
    res, bar = [], threading.Barrier(THREADS)

    def go():
        bar.wait()
        try:
            r = sb.api("createfolder", folderid=leases, name=name)
            res.append(r["result"])
            if r["result"] == 0:
                created.append(r["metadata"]["folderid"])
        except Exception as e:
            res.append(f"exc:{type(e).__name__}")
    ths = [threading.Thread(target=go) for _ in range(THREADS)]
    [x.start() for x in ths]; [x.join(120) for x in ths]
    per_trial.append(res)
    if sum(str(r).startswith("exc") for r in res) >= 2:
        print("aborting: network errors", res); break
    time.sleep(1.5)
winners = [r.count(0) for r in per_trial]
print("R06 lease trials:", len(per_trial), "winners per trial:", winners)
print("R06 trials with exactly one winner:", sum(w == 1 for w in winners), "/", len(per_trial))
for fid in created:
    sb.api("deletefolder", folderid=fid)

# Revisions: overwrite a file 3 times via rclone, then list revisions (GET and POST variants).
src = FIX / "rev2.txt"
for i in range(3):
    src.write_bytes(f"rev2 content {i}\n".encode())
    sb.rclone("copyto", str(src), sb.REMOTE + "phase0-live/rev2.txt", "--ignore-times")
    time.sleep(1.5)
fid = sb.entry_id("phase0-live/rev2.txt")
for m in ("GET", "POST"):
    sb.WRITE_METHODS.discard("listrevisions") if m == "GET" else sb.WRITE_METHODS.add("listrevisions")
    r = sb.api("listrevisions", fileid=fid)
    print(f"R06 listrevisions via {m}: result={r.get('result')} error={r.get('error')} revisions={len(r.get('revisions', []))}")
    if r.get("result") == 0:
        print("   revision sizes:", [x.get("size") for x in r["revisions"]])
cs = sb.api("checksumfile", fileid=fid)
print("checksumfile result:", cs.get("result"), "hash keys:", sorted(k for k in cs if k in ("sha1", "md5", "sha256")))
