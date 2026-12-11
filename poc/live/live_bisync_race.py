"""LIVE: two simulated devices bisync against <sandbox>/phase0-live/race-<n> on real pCloud.

Forces the stale-listing interleave (device a lists, then uploads a big file slowly before
doc.txt; device b completes a full run in that window). Then checks whether the overwritten
edit is recoverable from pCloud file revisions (listrevisions SHA1).
Run: python -I poc/live/live_bisync_race.py <fixtures-dir> [trials]
"""
import hashlib, json, os, shutil, subprocess, sys, threading, time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).parent))
import sandbox as sb  # noqa: E402

FIX = Path(sys.argv[1]).resolve()
TRIALS = int(sys.argv[2]) if len(sys.argv) > 2 else 3
LEASE = len(sys.argv) > 3 and sys.argv[3] == "lease"  # serialize runs with an atomic createfolder lease
FLAGS = ["--compare", "size,modtime,checksum", "--resilient", "--recover", "--max-lock", "2m",
         "--conflict-resolve", "none", "--conflict-loser", "num", "--exclude", "*.partial"]
NL = b"\n"
results = []


LEASE_PARENT = None


def acquire(name):
    """Atomic cross-device lease: createfolder succeeds for exactly one caller (proven R06)."""
    while True:
        r = sb.api("createfolder", folderid=LEASE_PARENT, name=name)
        if r["result"] == 0:
            return r["metadata"]["folderid"]
        if r["result"] != 2004:
            raise RuntimeError(f"lease error {r}")
        time.sleep(1)


def bisync(remote, d, extra=()):
    if LEASE and LEASE_PARENT:
        lid = acquire("lease-" + remote.rsplit("/", 1)[-1])
        try:
            return _bisync(remote, d, extra)
        finally:
            sb.api("deletefolder", folderid=lid)
    return _bisync(remote, d, extra)


def _bisync(remote, d, extra=()):
    return sb.rclone("bisync", str(FIX / d), remote, "--workdir", str(FIX / f"st-{d}"), *FLAGS, *extra,
                     check=False).returncode


if LEASE:
    sb.rclone("mkdir", sb.REMOTE + "phase0-live/leases")
    LEASE_PARENT = sb.folder_id("phase0-live/leases")
for t in range(TRIALS):
    remote = sb.REMOTE + f"phase0-live/race-{t}"
    sb.rclone("purge", remote, check=False)
    for d in ("a", "b"):
        shutil.rmtree(FIX / d, ignore_errors=True); shutil.rmtree(FIX / f"st-{d}", ignore_errors=True)
    seed = FIX / "seed"; shutil.rmtree(seed, ignore_errors=True); seed.mkdir(parents=True)
    (seed / "doc.txt").write_bytes(b"base" + NL)
    for i in range(10):
        (seed / f"stable{i}.txt").write_bytes(b"stable %d" % i + NL)
    for f in seed.iterdir():
        os.utime(f, (1_700_000_000, 1_700_000_000))
    sb.rclone("copy", str(seed), remote)
    for d in ("a", "b"):
        shutil.copytree(seed, FIX / d)
        rc = bisync(remote, d, ["--resync"])
        assert rc == 0, f"resync {d} rc={rc}"
    va, vb = b"A%d edit" % t + NL, b"B%d edit longer" % t + NL
    (FIX / "a" / "doc.txt").write_bytes(va)
    (FIX / "b" / "doc.txt").write_bytes(vb)
    (FIX / "a" / "big.bin").write_bytes(os.urandom(24 * 1024 * 1024))
    ta = threading.Thread(target=bisync, args=(remote, "a", ["--transfers", "1", "--order-by",
                                                             "size,descending", "--bwlimit", "4M"]))
    ta.start(); time.sleep(4); rcb = bisync(remote, "b"); ta.join()
    bisync(remote, "a"); bisync(remote, "b")
    names = [e["Name"] for e in json.loads(sb.rclone("lsjson", remote).stdout)]
    present = set()
    for n in names:
        if n.startswith("doc.txt"):
            present.add(sb.rclone("cat", f"{remote}/{n}").stdout.encode())
    lost = [v for v in (va, vb) if v not in present]
    recoverable = "n/a: listrevisions not permitted for OAuth tokens (result 1000)"
    res = {"trial": t, "lease": LEASE, "b_rc": rcb, "lost": [v.decode().strip() for v in lost],
           "recoverable_from_revisions": recoverable, "doc_variants_present": sorted(x.decode().strip() for x in present)}
    results.append(res)
    print(json.dumps(res))
(FIX / f"live_bisync_race{'_lease' if LEASE else ''}.json").write_text(json.dumps(results, indent=2))
