"""Disposable proof: two devices bisync the same edited file at (nearly) the same time.

Local fixtures only. A trial is a LOSS when one edited version exists nowhere afterwards
(device, cloud or conflict copy). A trial is INVALID if the devices did not converge.

python -I poc/bisync_race.py <rclone.exe> <short-workdir> [trials] [bulk-files-on-a] [slow|fast] [backup]

slow: deterministic stale-listing interleaving. Device a lists, then spends ~2 s uploading
a big file before doc.txt; device b completes a full run inside that window.
"""
import hashlib, os, shutil, subprocess, sys, threading, time
from pathlib import Path

RCLONE, BASE = sys.argv[1], Path(sys.argv[2])
TRIALS = int(sys.argv[3]) if len(sys.argv) > 3 else 20
BULK = int(sys.argv[4]) if len(sys.argv) > 4 else 0
SLOW = len(sys.argv) > 5 and sys.argv[5] == "slow"
BACKUP = len(sys.argv) > 6 and sys.argv[6] == "backup"  # keep overwritten/deleted cloud files
FLAGS = ["--compare", "size,modtime,checksum", "--resilient", "--recover", "--max-lock", "2m",
         "--conflict-resolve", "none", "--conflict-loser", "num"]
NL = b"\n"


def bisync(d, extra=()):
    p = subprocess.run([RCLONE, "bisync", str(BASE / d), str(BASE / "cloud"), "--workdir",
                        str(BASE / f"state-{d}"), *FLAGS, *extra,
                        *(["--backup-dir2", str(BASE / "cloud-backup" / d)] if BACKUP else [])], capture_output=True, text=True)
    return p.returncode


def hashes():
    out = set()
    for f in BASE.rglob("*"):
        if f.is_file() and "state-" not in f.as_posix():
            out.add(hashlib.sha256(f.read_bytes()).hexdigest())
    return out


losses = invalid = 0
for t in range(TRIALS):
    if BASE.exists():
        shutil.rmtree(BASE)
    for d in ("cloud", "a", "b"):
        (BASE / d).mkdir(parents=True)
        (BASE / d / "doc.txt").write_bytes(b"base" + NL)
        for i in range(10):  # unchanged files so the "all files changed" guard does not trip
            (BASE / d / f"stable{i}.txt").write_bytes(b"stable %d" % i + NL)
        for f in (BASE / d).iterdir():  # identical mtimes, else other devices see "all files changed"
            os.utime(f, (1_700_000_000, 1_700_000_000))
    bisync("a", ["--resync"]); bisync("b", ["--resync"])
    va, vb = b"A%d" % t + NL, b"B%d longer" % t + NL
    (BASE / "a" / "doc.txt").write_bytes(va)
    (BASE / "b" / "doc.txt").write_bytes(vb)
    for i in range(BULK):
        (BASE / "a" / f"bulk{i}.txt").write_bytes(b"%d-%d" % (t, i) + NL)
    if SLOW:
        (BASE / "a" / "big.bin").write_bytes(bytes(8 * 1024 * 1024))
        ta = threading.Thread(target=bisync, args=("a", ["--transfers", "1", "--order-by",
                                                         "size,descending", "--bwlimit", "4M"]))
        ta.start(); time.sleep(0.7); bisync("b"); ta.join()
    else:
        ths = [threading.Thread(target=bisync, args=(d,)) for d in ("a", "b")]
        [x.start() for x in ths]; [x.join() for x in ths]
    bisync("a"); bisync("b")
    hs = hashes()
    lost = [v for v in (va, vb) if hashlib.sha256(v).hexdigest() not in hs]
    def snap(d):  # doc.txt plus conflict copies, as a comparable mapping
        return {f.name: f.read_bytes() for f in (BASE / d).glob("doc.txt*")}
    cloud_doc = snap("cloud")
    synced = cloud_doc != {"doc.txt": b"base" + NL} and all(snap(d) == cloud_doc for d in ("a", "b"))
    losses += bool(lost)
    invalid += not synced
    conflicts = sorted(p.name for p in (BASE / "cloud").glob("doc.txt.conflict*"))
    print(f"trial {t}: {'LOSS ' + str(lost) if lost else 'ok'} synced={synced} cloud={cloud_doc!r} conflicts={conflicts}")
print(f"RESULT: {losses}/{TRIALS} trials lost an edit; {invalid} trials did not converge (invalid)")
